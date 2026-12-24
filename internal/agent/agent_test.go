package agent

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/incident"
	"github.com/anuragdevon/oncall-agent/internal/model"
	"github.com/anuragdevon/oncall-agent/internal/replay"
	"github.com/anuragdevon/oncall-agent/internal/store"
)

func TestRunInvestigatesAndConcludes(t *testing.T) {
	m := script(callLogs, callMetrics, conclude)
	d, tools := deps(t, m)
	var live []replay.Event
	d.Observe = func(e replay.Event) { live = append(live, e) }

	res := run(t, d, Options{})
	if res.Status != StatusConcluded || res.Steps != 3 || res.Report == nil || res.Report.Cause != "slow_query" {
		t.Fatalf("result = %+v", res)
	}
	if got := strings.Join(tools.calls, "|"); got != `logs {"q":"error"}|metrics {"service":"db"}` {
		t.Errorf("tool calls: %s", got)
	}
	if !strings.Contains(m.prompts[1], "L1 error timeout") {
		t.Error("the second prompt doesn't show the first result")
	}
	exported := events(t, d)
	if kinds(exported) != "step step step" {
		t.Errorf("events: %s", kinds(exported))
	}
	if len(live) != len(exported) {
		t.Errorf("observer saw %d events, export has %d", len(live), len(exported))
	}
	var sum agentapi.Usage
	for _, e := range exported {
		sum.Add(*e.Usage)
	}
	if sum != res.Usage || sum.InputTokens == 0 {
		t.Errorf("event usage %+v, result usage %+v", sum, res.Usage)
	}
}

func TestIntentIsJournaledBeforeEachCall(t *testing.T) {
	d, _ := deps(t, script(callLogs, conclude))
	run(t, d, Options{})
	var got []string
	for _, e := range journal(t, d) {
		got = append(got, strings.TrimPrefix(reflect.TypeOf(e.Data).String(), "store."))
	}
	want := "Started ModelIntent ModelResult ToolIntent ToolResult ModelIntent ModelResult Concluded"
	if strings.Join(got, " ") != want {
		t.Errorf("journal: %s\nwant:    %s", strings.Join(got, " "), want)
	}
}

func TestBadRepliesAreExplainedAndRepaired(t *testing.T) {
	swap := func(old, new string) string { return strings.Replace(conclude, old, new, 1) }
	tests := map[string]struct {
		bad  string
		want string // in the note, and shown to the model
	}{
		"not JSON":           {`I think it's the db`, "not valid JSON"},
		"no tool":            {`{"thought":"x"}`, "tool"},
		"unknown tool":       {`{"thought":"x","tool":"ssh","args":{}}`, `no tool called "ssh"`},
		"args not an object": {`{"thought":"x","tool":"logs","args":[1]}`, "args must be a JSON object"},
		"identical call":     {`{"thought":"again","tool":"logs","args":{ "q" : "error" }}`, "already made this exact call at step 1"},
		"unknown cause":      {swap("slow_query", "gremlins"), `"gremlins" is not a known cause`},
		"unknown service":    {swap(`"service":"db"`, `"service":"mainframe"`), `"mainframe" is not a service`},
		"unseen citation":    {swap(`"L1"`, `"L99"`), "L99"},
		"no evidence":        {swap(`{"why":"timeout","id":"L1"}`, ``), "cite"},
		"no summary":         {swap("db is slow", " "), "summary"},
		"bad confidence":     {swap("0.8", "80"), "confidence"},
		"bad fix kind":       {swap("restart", "reboot_dc"), `"reboot_dc"`},
		"fix elsewhere":      {swap(`"restart","service":"db"`, `"restart","service":"moon"`), `"moon"`},
		"fixing no fault":    {swap("slow_query", "no_fault"), "false alarm"},
		"wrong type":         {swap(`"db is slow"`, `7`), "summary"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := script(callLogs, tt.bad, conclude)
			d, tools := deps(t, m)
			res := run(t, d, Options{})
			if res.Status != StatusConcluded || res.Steps != 2 {
				t.Fatalf("result = %+v", res)
			}
			if len(tools.calls) != 1 {
				t.Errorf("a rejected action reached the tools: %v", tools.calls)
			}
			ev := events(t, d)
			if kinds(ev) != "step rejected step" {
				t.Fatalf("events: %s", kinds(ev))
			}
			if !strings.Contains(ev[1].Note, tt.want) {
				t.Errorf("note = %q, want %q in it", ev[1].Note, tt.want)
			}
			if !strings.Contains(m.prompts[2], ev[1].Note) {
				t.Error("the model wasn't told why")
			}
		})
	}
}

func TestLooseButClearRepliesAreAccepted(t *testing.T) {
	m := script(`{"thought":"x","tool":"logs","args":"{\"q\":\"error\"}"}`, conclude)
	d, tools := deps(t, m)
	if res := run(t, d, Options{}); res.Status != StatusConcluded {
		t.Fatalf("result = %+v", res)
	}
	if tools.calls[0] != `logs {"q":"error"}` {
		t.Errorf("args sent as a string weren't unwrapped: %v", tools.calls)
	}
}

func TestHostCanRefuseAFix(t *testing.T) {
	d, _ := deps(t, script(callLogs, conclude, strings.Replace(conclude, `"restart"`, `"none"`, 1)))
	d.CheckFix = func(f incident.Fix) error {
		if f.Kind == incident.FixRestart {
			return errors.New("db can't be restarted")
		}
		return nil
	}
	res := run(t, d, Options{})
	if res.Report == nil || res.Report.Fix.Kind != incident.FixNone {
		t.Fatalf("result = %+v", res)
	}
	if ev := events(t, d); !strings.Contains(ev[1].Note, "db can't be restarted") {
		t.Errorf("note = %q", ev[1].Note)
	}
}

func TestRepairAttemptsAreBounded(t *testing.T) {
	d, _ := deps(t, script("x", "x", "x", "x", "x", conclude))
	res := run(t, d, Options{})
	if res.Status != StatusInvalidReplies || res.Report != nil || res.Resumable() {
		t.Fatalf("result = %+v", res)
	}
	if n := count[store.Rejected](journal(t, d)); n != maxRepairs {
		t.Errorf("%d attempts, want %d", n, maxRepairs)
	}
}

func TestUnusableReplyIsRepairedAndCharged(t *testing.T) {
	d, _ := deps(t, script(&model.Error{Kind: model.BadReply, Msg: "cut off"}, callLogs, conclude))
	res := run(t, d, Options{})
	if res.Status != StatusConcluded || kinds(events(t, d)) != "rejected step step" {
		t.Fatalf("result = %+v, events %s", res, kinds(events(t, d)))
	}
}

func TestStepLimitEndsWithoutAReport(t *testing.T) {
	more := `{"thought":"more","tool":"logs","args":{"q":"b"}}`
	m := script(callLogs, callMetrics, more, more, more)
	d, tools := deps(t, m)
	res := run(t, d, Options{Budget: store.Budget{MaxSteps: 3}})
	if res.Status != StatusOutOfSteps || res.Report != nil {
		t.Fatalf("result = %+v", res)
	}
	if len(tools.calls) != 2 {
		t.Errorf("%d tool calls, want 2: the last step is only for concluding", len(tools.calls))
	}
	if !strings.Contains(m.prompts[2], "must conclude") {
		t.Error("the last prompt doesn't say to conclude")
	}
	if strings.Contains(m.prompts[0], "must conclude") {
		t.Error("the first prompt already says to conclude")
	}
}

func TestTokenLimitEndsWithoutAReport(t *testing.T) {
	d, _ := deps(t, script(callLogs, conclude))
	res := run(t, d, Options{Budget: store.Budget{MaxTokens: 10}})
	if res.Status != StatusOutOfTokens || res.Report != nil || res.Steps != 1 {
		t.Fatalf("result = %+v", res)
	}
}

type stuck struct{}

func (stuck) Name() string { return "fake" }
func (stuck) Complete(ctx context.Context, _ agentapi.Request) (agentapi.Response, error) {
	<-ctx.Done()
	return agentapi.Response{}, ctx.Err()
}

func TestWallClockLimitInterruptsAStuckModel(t *testing.T) {
	d, _ := deps(t, stuck{})
	res := run(t, d, Options{Budget: store.Budget{MaxWall: 50 * time.Millisecond}})
	if res.Status != StatusOutOfTime || res.Report != nil {
		t.Fatalf("result = %+v", res)
	}
}

func TestTransientErrorsAreRetried(t *testing.T) {
	boom := &model.Error{Kind: model.Transient, Msg: "overloaded"}
	d, _ := deps(t, script(boom, boom, callLogs, conclude))
	if res := run(t, d, Options{}); res.Status != StatusConcluded || res.Steps != 2 {
		t.Fatalf("result = %+v", res)
	}
}

func TestLastingOutagePausesAndResumes(t *testing.T) {
	boom := &model.Error{Kind: model.Transient, Msg: "overloaded"}
	d, _ := deps(t, script(callLogs, boom, boom, boom, boom, conclude))
	res := run(t, d, Options{})
	if res.Status != StatusModelUnavailable || !res.Resumable() {
		t.Fatalf("result = %+v", res)
	}
	res, err := Resume(t.Context(), d, "r1")
	if err != nil || res.Status != StatusConcluded || res.Steps != 2 {
		t.Fatalf("resumed = %+v, %v", res, err)
	}
	if k := kinds(events(t, d)); k != "step resume step" {
		t.Errorf("events: %s (a pause is not a crash)", k)
	}
}

func TestLongRateLimitPausesInsteadOfFailing(t *testing.T) {
	limit := &model.Error{Kind: model.RateLimited, Msg: "slow down", RetryAfter: time.Hour}
	d, _ := deps(t, script(callLogs, limit, conclude))
	res := run(t, d, Options{})
	if res.Status != StatusRateLimited || !res.Resumable() || time.Until(res.ResumeAfter) < 50*time.Minute {
		t.Fatalf("result = %+v", res)
	}
	res, err := Resume(t.Context(), d, "r1")
	if err != nil || res.Status != StatusConcluded {
		t.Fatalf("resumed = %+v, %v", res, err)
	}
}

func TestShortRateLimitIsWaitedOut(t *testing.T) {
	limit := &model.Error{Kind: model.RateLimited, Msg: "slow down", RetryAfter: 10 * time.Millisecond}
	d, _ := deps(t, script(limit, callLogs, conclude))
	start := time.Now()
	if res := run(t, d, Options{}); res.Status != StatusConcluded || time.Since(start) < 10*time.Millisecond {
		t.Fatalf("result = %+v after %s", res, time.Since(start))
	}
}

func TestPermanentErrorPausesAtOnce(t *testing.T) {
	d, _ := deps(t, script(&model.Error{Kind: model.Permanent, Msg: "not logged in"}, conclude))
	res := run(t, d, Options{})
	if res.Status != StatusModelError || !res.Resumable() || !strings.Contains(res.Reason, "not logged in") {
		t.Fatalf("result = %+v", res)
	}
}

func TestCancelInterruptsAndResumes(t *testing.T) {
	d, _ := deps(t, stuck{})
	ctx, cancel := context.WithCancel(t.Context())
	d.Store.OnAppend = func(_ string, e store.Event) {
		if _, ok := e.Data.(store.ModelIntent); ok {
			cancel()
		}
	}
	res, err := Run(ctx, d, Options{RunID: "r1", Incident: meta})
	if err != nil || res.Status != StatusInterrupted || !res.Resumable() {
		t.Fatalf("result = %+v, %v", res, err)
	}
	d.Store.OnAppend = nil
	d.Model = script(callLogs, conclude)
	if res, err = Resume(t.Context(), d, "r1"); err != nil || res.Status != StatusConcluded {
		t.Fatalf("resumed = %+v, %v", res, err)
	}
}

func TestResumeOfAFinishedRunChangesNothing(t *testing.T) {
	d, _ := deps(t, script(callLogs, conclude))
	first := run(t, d, Options{})
	before := len(journal(t, d))
	again, err := Resume(t.Context(), d, "r1")
	if err != nil || !reflect.DeepEqual(first, again) {
		t.Fatalf("first %+v\nagain %+v, %v", first, again, err)
	}
	if len(journal(t, d)) != before {
		t.Error("the journal grew")
	}
}

func TestResumeRefusesAnotherModel(t *testing.T) {
	d, _ := deps(t, script(&model.Error{Kind: model.Permanent, Msg: "x"}))
	run(t, d, Options{})
	d.Model = model.NewScripted("other")
	if _, err := Resume(t.Context(), d, "r1"); err == nil || !strings.Contains(err.Error(), "other") {
		t.Fatalf("err = %v", err)
	}
}

func TestARunBeingWorkedOnCannotBeResumed(t *testing.T) {
	d, _ := deps(t, script())
	if err := d.Store.Create(t.Context(), "r1", store.Started{Model: "fake"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.Acquire(t.Context(), "r1", time.Minute); err != nil {
		t.Fatal(err)
	}
	d.LeaseWait = 100 * time.Millisecond
	if _, err := Resume(t.Context(), d, "r1"); !errors.Is(err, store.ErrBusy) {
		t.Fatalf("err = %v, want ErrBusy", err)
	}
}

func TestLosingTheLeaseStopsTheWorker(t *testing.T) {
	d, tools := deps(t, nil)
	path := filepath.Join(t.TempDir(), "j.db")
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	d.Store = s
	d.Model = &thief{Model: script(callLogs, conclude), steal: func() {
		// What a takeover does to the row, without having to wait for the lease to run out.
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Error(err)
			return
		}
		defer db.Close()
		if _, err := db.Exec("UPDATE runs SET fence = fence + 1"); err != nil {
			t.Error(err)
		}
	}}
	_, err = Run(t.Context(), d, Options{RunID: "r1", Incident: meta})
	if !errors.Is(err, store.ErrFenced) {
		t.Fatalf("err = %v, want ErrFenced", err)
	}
	if len(tools.calls) != 0 {
		t.Error("the old worker went on working")
	}
}

type thief struct {
	agentapi.Model
	steal func()
}

func (m *thief) Complete(ctx context.Context, r agentapi.Request) (agentapi.Response, error) {
	m.steal()
	return m.Model.Complete(context.WithoutCancel(ctx), r)
}
