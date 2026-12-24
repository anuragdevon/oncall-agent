package remedy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/agent"
	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/incident"
	"github.com/anuragdevon/oncall-agent/internal/model"
	"github.com/anuragdevon/oncall-agent/internal/replay"
	"github.com/anuragdevon/oncall-agent/internal/store"
)

// These tests run the whole flow (investigate, approve, fix, recheck) in a child process, kill it
// with SIGKILL, and let a second process finish. The "shop" is a file, so it outlives the child.
// It does not deduplicate, so a fix sent twice shows up as two lines.

const childEnv = "ONCALL_CRASH_CHILD"

type childConfig struct {
	Dir     string
	BlockAt string // where to stop and wait for the parent's SIGKILL
	KillAt  int    // SIGKILL itself right after committing this journal entry
	Unsure  bool   // the shop can't say whether a fix ran
}

func TestMain(m *testing.M) {
	if raw := os.Getenv(childEnv); raw != "" {
		var c childConfig
		if err := json.Unmarshal([]byte(raw), &c); err != nil {
			panic(err)
		}
		if err := c.run(context.Background()); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func (c childConfig) reach(point string) {
	if c.BlockAt == point {
		fmt.Println("BLOCKED")
		select {}
	}
}

func (c childConfig) log(file, line string) error {
	f, err := os.OpenFile(filepath.Join(c.Dir, file), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintln(f, line)
	return err
}

type childModel struct {
	*model.Scripted
	c childConfig
}

func (m childModel) Complete(ctx context.Context, r agentapi.Request) (agentapi.Response, error) {
	m.c.reach(fmt.Sprintf("model call %d", agent.Turn(r)+1))
	return m.Scripted.Complete(ctx, r)
}

type childTools struct{ c childConfig }

func (childTools) Specs() []agentapi.ToolSpec {
	return []agentapi.ToolSpec{{Name: "logs", Schema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)}}
}

func (t childTools) Call(_ context.Context, _ string, args json.RawMessage) agentapi.ToolResult {
	t.c.reach("tool call")
	if strings.Contains(string(args), "web") {
		return agentapi.ToolResult{Text: "L1 upstream db timeout", Refs: []string{"L1"}}
	}
	return agentapi.ToolResult{Text: "L2 pool <exhausted> & stuck", Refs: []string{"L2"}}
}

type fileShop struct{ c childConfig }

func (fileShop) Plan(context.Context, incident.Fix) (incident.Plan, error) {
	return incident.Plan{Target: "shop-1"}, nil
}

func (s fileShop) Apply(_ context.Context, key string, _ incident.Fix, _ incident.Plan) error {
	s.c.reach("before the fix runs")
	err := s.c.log("shop", key)
	s.c.reach("after the fix ran")
	return err
}

func (s fileShop) Applied(_ context.Context, key string) (bool, error) {
	if s.c.Unsure {
		return false, errors.New("shop unreachable")
	}
	b, err := os.ReadFile(filepath.Join(s.c.Dir, "shop"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return strings.Contains(string(b), key), err
}

func (s fileShop) Healthy(context.Context) (bool, string, error) { return true, "ok", nil }

type childResult struct {
	Report *agentapi.Report
	Steps  int
	Fix    Status
}

func (c childConfig) run(ctx context.Context) error {
	s, err := store.Open(filepath.Join(c.Dir, "journal.db"))
	if err != nil {
		return err
	}
	defer s.Close()
	s.OnAppend = func(_ string, e store.Event) {
		if e.Seq == c.KillAt {
			syscall.Kill(os.Getpid(), syscall.SIGKILL)
			select {}
		}
	}
	concludeWith := func(id string) string {
		return `{"thought":"t","tool":"conclude","args":{"service":"db","cause":"connection_leak","summary":"s","evidence":[{"why":"w","id":"` + id +
			`"}],"fix":{"kind":"restart","service":"db","key":"","value":"","reason":"r"},"confidence":0.9}}`
	}
	m := model.NewScripted("script",
		model.Reply{JSON: `{"thought":"a","tool":"logs","args":{"q":"web"}}`},
		model.Reply{JSON: concludeWith("L2")}, // not seen yet, so it is rejected
		model.Reply{JSON: `{"thought":"b","tool":"logs","args":{"q":"db"}}`},
		model.Reply{JSON: concludeWith("L2")})
	m.Pick = agent.Turn

	const ttl = 700 * time.Millisecond
	ad := agent.Deps{Store: s, Model: childModel{m, c}, Tools: childTools{c}, LeaseTTL: ttl,
		Observe: func(e replay.Event) {
			if e.Kind == replay.KindStep && e.Result != nil {
				c.reach("tool result")
			}
		}}
	res, err := agent.Run(ctx, ad, agent.Options{RunID: "r1", Incident: snap.Meta})
	if errors.Is(err, store.ErrExists) {
		res, err = agent.Resume(ctx, ad, "r1")
	}
	if err != nil {
		return err
	}
	if res.Report == nil {
		return fmt.Errorf("no report: %+v", res)
	}
	rd := Deps{Store: s, Target: fileShop{c}, Snapshot: snap, LeaseTTL: ttl, HealthEvery: time.Millisecond, ClearFor: 3 * time.Millisecond}
	if err := Approve(ctx, rd, "r1", res.Report.Fix, incident.Plan{Target: "shop-1"}, "ana"); err != nil && !errors.Is(err, ErrAlreadySent) {
		return err
	}
	out, err := Execute(ctx, rd, "r1")
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(childResult{Report: res.Report, Steps: res.Steps, Fix: out.Status})
}

func (c childConfig) command(t *testing.T) (*exec.Cmd, *bytes.Buffer) {
	t.Helper()
	raw, err := json.Marshal(c)
	must(t, err)
	exe, err := os.Executable()
	must(t, err)
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), childEnv+"="+string(raw))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	return cmd, &stderr
}

// finish runs a child to completion.
func (c childConfig) finish(t *testing.T) childResult {
	t.Helper()
	cmd, stderr := c.command(t)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("child: %v\n%s", err, stderr)
	}
	var r childResult
	must(t, json.Unmarshal(out, &r))
	return r
}

// die runs a child that must end by SIGKILL: its own, or ours once it reports being blocked.
func (c childConfig) die(t *testing.T) {
	t.Helper()
	cmd, stderr := c.command(t)
	stdout, err := cmd.StdoutPipe()
	must(t, err)
	must(t, cmd.Start())
	if c.BlockAt != "" {
		line, err := bufio.NewReader(stdout).ReadString('\n')
		if err != nil || line != "BLOCKED\n" {
			t.Errorf("child never reached %q: got %q, %v\n%s", c.BlockAt, line, err, stderr)
		}
		must(t, cmd.Process.Kill())
	} else {
		_, _ = io.Copy(io.Discard, stdout)
	}
	err = cmd.Wait()
	ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !ok || ws.Signal() != syscall.SIGKILL {
		t.Fatalf("child ended with %v, want SIGKILL\n%s", err, stderr)
	}
}

type history struct {
	Journal int
	Steps   []replay.Event // steps and rejections, without times
	Kinds   string
}

func (c childConfig) history(t *testing.T) history {
	t.Helper()
	s, err := store.Open(filepath.Join(c.Dir, "journal.db"))
	must(t, err)
	defer s.Close()
	raw, err := s.Events(t.Context(), "r1")
	must(t, err)
	h := history{Journal: len(raw)}
	var kinds []string
	for _, e := range store.Project(raw) {
		kinds = append(kinds, string(e.Kind))
		if e.Kind == replay.KindStep || e.Kind == replay.KindRejected {
			e.Seq, e.At, e.Millis = 0, time.Time{}, 0
			h.Steps = append(h.Steps, e)
		}
	}
	h.Kinds = strings.Join(kinds, " ")
	return h
}

func (c childConfig) fixesSent(t *testing.T) int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(c.Dir, "shop"))
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	must(t, err)
	return bytes.Count(b, []byte("\n"))
}

// baseline is one uninterrupted run, the standard every crashed run is held to.
var baseline = struct {
	sync.Once
	result  childResult
	history history
}{}

func wantBaseline(t *testing.T) (childResult, history) {
	t.Helper()
	baseline.Do(func() {
		dir, err := os.MkdirTemp("", "oncall-baseline-")
		must(t, err)
		defer os.RemoveAll(dir)
		c := childConfig{Dir: dir}
		baseline.result = c.finish(t)
		baseline.history = c.history(t)
		if n := c.fixesSent(t); n != 1 {
			t.Errorf("baseline sent the fix %d times", n)
		}
	})
	if baseline.history.Kinds != "step rejected step step approval fix recheck" {
		t.Fatalf("baseline is not usable: %+v", baseline.history)
	}
	return baseline.result, baseline.history
}

func checkRecovered(t *testing.T, c childConfig) history {
	t.Helper()
	wantResult, wantHistory := wantBaseline(t)
	got := c.finish(t)
	if !reflect.DeepEqual(got, wantResult) {
		t.Errorf("result differs\ngot  %+v\nwant %+v", got, wantResult)
	}
	h := c.history(t)
	if !reflect.DeepEqual(h.Steps, wantHistory.Steps) {
		t.Errorf("steps differ\ngot  %+v\nwant %+v", h.Steps, wantHistory.Steps)
	}
	if n := c.fixesSent(t); n != 1 {
		t.Errorf("the fix was sent %d times", n)
	}
	return h
}

func TestSIGKILLAtEachPoint(t *testing.T) {
	tests := map[string]string{ // point: replay events after recovery
		"model call 1":        "crash resume step rejected step step approval fix recheck",
		"model call 3":        "step rejected crash resume step step approval fix recheck",
		"tool call":           "crash resume step rejected step step approval fix recheck",
		"tool result":         "step crash resume rejected step step approval fix recheck",
		"before the fix runs": "step rejected step step approval crash resume fix recheck",
		"after the fix ran":   "step rejected step step approval crash resume fix recheck",
	}
	for point, kinds := range tests {
		t.Run(point, func(t *testing.T) {
			t.Parallel()
			c := childConfig{Dir: t.TempDir(), BlockAt: point}
			c.die(t)
			c.BlockAt = ""
			if h := checkRecovered(t, c); h.Kinds != kinds {
				t.Errorf("events: %s\nwant:   %s", h.Kinds, kinds)
			}
		})
	}
}

// Every gap between two journal entries is a place to die, so try them all.
func TestSIGKILLAfterEveryJournalEntry(t *testing.T) {
	_, h := wantBaseline(t)
	for n := 1; n <= h.Journal; n++ {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			t.Parallel()
			c := childConfig{Dir: t.TempDir(), KillAt: n}
			c.die(t)
			c.KillAt = 0
			checkRecovered(t, c)
		})
	}
}

func TestSIGKILLWithAnUnsureShopStopsForAPerson(t *testing.T) {
	for point, sent := range map[string]int{"before the fix runs": 0, "after the fix ran": 1} {
		t.Run(point, func(t *testing.T) {
			t.Parallel()
			c := childConfig{Dir: t.TempDir(), BlockAt: point}
			c.die(t)
			c.BlockAt, c.Unsure = "", true
			if got := c.finish(t); got.Fix != StatusNeedsHuman {
				t.Errorf("fix status = %s, want needs_human", got.Fix)
			}
			if n := c.fixesSent(t); n != sent {
				t.Errorf("the fix was sent %d times, want %d", n, sent)
			}
		})
	}
}

func TestTwoProcessesResumingShareNothingTwice(t *testing.T) {
	t.Parallel()
	c := childConfig{Dir: t.TempDir(), BlockAt: "tool result"}
	c.die(t)
	c.BlockAt = ""
	first, firstErr := c.command(t)
	second, secondErr := c.command(t)
	must(t, first.Start())
	must(t, second.Start())
	if err := errors.Join(first.Wait(), second.Wait()); err != nil {
		t.Fatalf("%v\n%s\n%s", err, firstErr, secondErr)
	}
	_, want := wantBaseline(t)
	if h := c.history(t); !reflect.DeepEqual(h.Steps, want.Steps) {
		t.Errorf("steps = %+v", h.Steps)
	}
	if n := c.fixesSent(t); n != 1 {
		t.Errorf("the fix was sent %d times", n)
	}
}
