package model

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
)

// fakeCLI writes a shell script that stands in for the claude binary.
func fakeCLI(t *testing.T, body string) *ClaudeCLI {
	t.Helper()
	path := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return &ClaudeCLI{Model: "claude-haiku-5-5", Path: path}
}

var req = agentapi.Request{System: "sys", Prompt: "hello" + CacheBreak + " there", Schema: json.RawMessage(`{"type":"object"}`)}

func TestCLISendsPromptOnStdinFromAnEmptyDirWithoutTheKey(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-secret")
	out := filepath.Join(t.TempDir(), "seen")
	m := fakeCLI(t, `{ echo "args: $*"; echo "stdin: $(cat)"; echo "key: [$ANTHROPIC_API_KEY]"; echo "files: [$(ls -A)]"; } > '`+out+`'
echo '{"is_error":false,"structured_output":{"tool":"x"},"total_cost_usd":0.5,"usage":{"input_tokens":1,"cache_read_input_tokens":20,"cache_creation_input_tokens":300,"output_tokens":7}}'`)
	r, err := m.Complete(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if string(r.JSON) != `{"tool":"x"}` {
		t.Errorf("JSON = %s", r.JSON)
	}
	if want := (agentapi.Usage{InputTokens: 321, CachedTokens: 20, OutputTokens: 7, EstimatedCostUSD: 0.5}); r.Usage != want {
		t.Errorf("usage = %+v, want %+v", r.Usage, want)
	}
	seen, _ := os.ReadFile(out)
	for _, want := range []string{"stdin: hello there\n", "key: []", "files: []", "--model claude-haiku-5-5",
		"--system-prompt sys", "--safe-mode", "--strict-mcp-config", "--no-session-persistence", `--json-schema {"type":"object"}`} {
		if !strings.Contains(string(seen), want) {
			t.Errorf("missing %q in:\n%s", want, seen)
		}
	}
	if strings.Contains(string(seen), "--bare") {
		t.Error("--bare disables the login")
	}
}

func TestCLIErrorsAreClassified(t *testing.T) {
	tests := map[string]struct {
		body string
		want Kind
	}{
		"rate limit status":   {`echo '{"is_error":true,"api_error_status":429,"result":"slow"}'; exit 1`, RateLimited},
		"usage limit message": {`echo '{"is_error":true,"result":"You have hit your session limit · resets 3pm"}'; exit 1`, RateLimited},
		"overloaded":          {`echo '{"is_error":true,"api_error_status":529,"result":"overloaded"}'; exit 1`, Transient},
		"logged out":          {`echo '{"is_error":true,"result":"Not logged in · Please run /login"}'; exit 1`, Permanent},
		"bad request":         {`echo '{"is_error":true,"api_error_status":400,"result":"bad"}'; exit 1`, Permanent},
		"error with output":   {`echo '{"is_error":true,"structured_output":{"tool":"x"},"api_error_status":500,"result":"x"}'`, Transient},
		"no structured reply": {`echo '{"is_error":false,"result":"I would rather chat"}'`, BadReply},
		"schema retries":      {`echo '{"is_error":true,"subtype":"error_max_structured_output_retries"}'; exit 1`, BadReply},
		"not JSON":            {`echo oops`, Transient},
		"crash":               {`echo "dyld: boom" >&2; exit 134`, Transient},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := fakeCLI(t, tt.body).Complete(t.Context(), req)
			if err == nil || KindOf(err) != tt.want {
				t.Errorf("got %v (%s), want %s", err, KindOf(err), tt.want)
			}
		})
	}
}

func TestCLIUsageIsKeptWhenTheReplyIsUnusable(t *testing.T) {
	r, err := fakeCLI(t, `echo '{"is_error":false,"result":"chat","usage":{"input_tokens":5,"output_tokens":6}}'`).Complete(t.Context(), req)
	if err == nil || r.Usage.InputTokens != 5 || r.Usage.OutputTokens != 6 {
		t.Fatalf("usage = %+v, err = %v", r.Usage, err)
	}
}

func TestCLIMissingBinaryIsPermanent(t *testing.T) {
	m := &ClaudeCLI{Model: "m", Path: filepath.Join(t.TempDir(), "nope")}
	if _, err := m.Complete(t.Context(), req); KindOf(err) != Permanent {
		t.Fatalf("got %v", err)
	}
}

func TestCLICancelKillsTheWholeProcessGroup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	m := fakeCLI(t, `sleep 300 & echo $! > '`+pidFile+`.tmp'; mv '`+pidFile+`.tmp' '`+pidFile+`'; wait`)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { _, err := m.Complete(ctx, req); done <- err }()

	var pid int
	for deadline := time.Now().Add(20 * time.Second); pid == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the fake CLI never started")
		}
		b, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	for deadline := time.Now().Add(10 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("grandchild %d outlived the cancel", pid)
		}
	}
}

// Real calls cost money or quota, so they run only when asked for.
func TestCLILive(t *testing.T) {
	if os.Getenv("ONCALL_LIVE_CLI") == "" {
		t.Skip("set ONCALL_LIVE_CLI=1 to call the installed claude")
	}
	m := &ClaudeCLI{Model: Haiku}
	r, err := m.Complete(t.Context(), agentapi.Request{
		System: "Answer with the requested JSON.",
		Prompt: "What is 2+2?",
		Schema: json.RawMessage(`{"type":"object","properties":{"answer":{"type":"integer"}},"required":["answer"],"additionalProperties":false}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ Answer int }
	if err := json.Unmarshal(r.JSON, &got); err != nil || got.Answer != 4 {
		t.Fatalf("reply %s: %v", r.JSON, err)
	}
	t.Logf("usage %+v, latency %s", r.Usage, r.Latency)
}
