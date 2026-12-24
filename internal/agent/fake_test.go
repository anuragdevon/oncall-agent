package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/incident"
	"github.com/anuragdevon/oncall-agent/internal/model"
	"github.com/anuragdevon/oncall-agent/internal/replay"
	"github.com/anuragdevon/oncall-agent/internal/store"
)

// fakeTools answers from a map keyed by "tool args".
type fakeTools struct {
	mu      sync.Mutex
	answers map[string]agentapi.ToolResult
	calls   []string
}

func (f *fakeTools) Specs() []agentapi.ToolSpec {
	return []agentapi.ToolSpec{
		{Name: "logs", Description: "Search logs.", Schema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}},"required":["q"]}`)},
		{Name: "metrics", Description: "Read metrics.", Schema: json.RawMessage(`{"type":"object","properties":{"service":{"type":"string"}},"required":["service"]}`)},
	}
}

func (f *fakeTools) Call(_ context.Context, name string, args json.RawMessage) agentapi.ToolResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := name + " " + string(args)
	f.calls = append(f.calls, key)
	if r, ok := f.answers[key]; ok {
		return r
	}
	return agentapi.ToolResult{Text: "L1 error timeout\nL2 warn slow", Refs: []string{"L1", "L2"}}
}

var meta = incident.Meta{
	ID:       "inc-test",
	Alert:    incident.Alert{Title: "Checkout errors", Service: "web", Detail: "5xx above 5%"},
	Services: []incident.Service{{Name: "web", DependsOn: []string{"db"}}, {Name: "db"}},
}

const (
	callLogs    = `{"thought":"errors first","tool":"logs","args":{"q":"error"}}`
	callMetrics = `{"thought":"then load","tool":"metrics","args":{"service":"db"}}`
	conclude    = `{"thought":"done","tool":"conclude","args":{"service":"db","cause":"slow_query","summary":"db is slow","evidence":[{"why":"timeout","id":"L1"}],"fix":{"kind":"restart","service":"db","key":"","value":"","reason":"r"},"confidence":0.8}}`
)

// recorder keeps the prompts a model was sent.
type recorder struct {
	agentapi.Model
	prompts []string
}

func (r *recorder) Complete(ctx context.Context, q agentapi.Request) (agentapi.Response, error) {
	r.prompts = append(r.prompts, q.Prompt)
	return r.Model.Complete(ctx, q)
}

func script(replies ...any) *recorder {
	var rs []model.Reply
	for _, r := range replies {
		switch r := r.(type) {
		case string:
			rs = append(rs, model.Reply{JSON: r})
		case error:
			rs = append(rs, model.Reply{Err: r})
		}
	}
	return &recorder{Model: model.NewScripted("fake", rs...)}
}

func deps(t *testing.T, m agentapi.Model) (Deps, *fakeTools) {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "j.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	tools := &fakeTools{answers: map[string]agentapi.ToolResult{}}
	return Deps{Store: s, Model: m, Tools: tools, RetryBase: time.Microsecond}, tools
}

func run(t *testing.T, d Deps, o Options) *Result {
	t.Helper()
	o.RunID, o.Incident = "r1", meta
	res, err := Run(t.Context(), d, o)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func events(t *testing.T, d Deps) []replay.Event {
	t.Helper()
	ev, err := Events(t.Context(), d.Store, "r1")
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func kinds(ev []replay.Event) string {
	var out []string
	for _, e := range ev {
		out = append(out, string(e.Kind))
	}
	return strings.Join(out, " ")
}

func journal(t *testing.T, d Deps) []store.Event {
	t.Helper()
	ev, err := d.Store.Events(t.Context(), "r1")
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func count[P store.Payload](ev []store.Event) int {
	return len(slices.DeleteFunc(slices.Clone(ev), func(e store.Event) bool { _, ok := e.Data.(P); return !ok }))
}
