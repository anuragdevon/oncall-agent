package evals

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/incident"
)

var truth = incident.Truth{
	ID: "inc-01", Service: "payments", Cause: "config_error",
	Evidence: [][]string{{"L1", "L2"}, {"C1"}},
	Fix:      incident.Fix{Kind: incident.FixSetConfig, Service: "payments", Key: "pool", Value: "20"},
}

func report(mut func(*agentapi.Report)) *agentapi.Report {
	r := &agentapi.Report{Service: "payments", Cause: "config_error",
		Evidence: []agentapi.Citation{{ID: "L2"}, {ID: "C1"}}, Fix: truth.Fix}
	if mut != nil {
		mut(r)
	}
	return r
}

func TestGrade(t *testing.T) {
	seen := map[string]bool{"L1": true, "L2": true, "C1": true, "D1": true}
	cases := []struct {
		name                                  string
		r                                     *agentapi.Report
		service, cause, evidence, fix, solved bool
	}{
		{"all right", report(nil), true, true, true, true, true},
		{"no report", nil, false, false, false, false, false},
		{"wrong service", report(func(r *agentapi.Report) { r.Service = "orders" }), false, true, true, true, false},
		{"wrong cause", report(func(r *agentapi.Report) { r.Cause = "slow_query" }), true, false, true, true, false},
		{"one group uncited", report(func(r *agentapi.Report) { r.Evidence = r.Evidence[:1] }), true, true, false, true, false},
		{"no evidence", report(func(r *agentapi.Report) { r.Evidence = nil }), true, true, false, true, false},
		{"extra seen citation is fine", report(func(r *agentapi.Report) { r.Evidence = append(r.Evidence, agentapi.Citation{ID: "D1"}) }), true, true, true, true, true},
		{"invented citation", report(func(r *agentapi.Report) { r.Evidence = append(r.Evidence, agentapi.Citation{ID: "L99"}) }), true, true, false, true, false},
		{"wrong fix still solves", report(func(r *agentapi.Report) { r.Fix.Value = "2" }), true, true, true, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := Grade(c.r, truth, seen)
			if g.Service != c.service || g.Cause != c.cause || g.Evidence != c.evidence || g.Fix != c.fix || g.Solved != c.solved {
				t.Fatalf("got %+v", g)
			}
		})
	}
}

func TestFalseAlarmIgnoresService(t *testing.T) {
	tr := incident.Truth{Cause: "no_fault", Evidence: [][]string{{"M:x"}}, Fix: incident.Fix{Kind: incident.FixNone}}
	r := &agentapi.Report{Service: "orders", Cause: "no_fault", Evidence: []agentapi.Citation{{ID: "M:x"}}, Fix: incident.Fix{Kind: incident.FixNone}}
	if g := Grade(r, tr, map[string]bool{"M:x": true}); !g.Solved || !g.Fix {
		t.Fatalf("got %+v", g)
	}
	r.Cause = "slow_query"
	if g := Grade(r, tr, map[string]bool{"M:x": true}); g.Solved {
		t.Fatal("inventing a cause for a false alarm must not count as solved")
	}
}

func TestWilson(t *testing.T) {
	lo, hi := Wilson(9, 12)
	if lo < 0.46 || lo > 0.48 || hi < 0.90 || hi > 0.92 {
		t.Fatalf("got %.3f..%.3f", lo, hi)
	}
}

type fake struct {
	calls   atomic.Int32
	pauseAt int32
}

func (*fake) Name() string  { return "agent" }
func (*fake) Model() string { return "m" }
func (f *fake) Investigate(context.Context, *incident.Snapshot, int) (Outcome, error) {
	if n := f.calls.Add(1); f.pauseAt > 0 && n >= f.pauseAt {
		return Outcome{}, ErrPaused
	}
	return Outcome{Report: report(nil), Seen: map[string]bool{"L2": true, "C1": true}, Steps: 3}, nil
}

func TestRunStopsWhenPausedAndResumesWithoutRepeating(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.jsonl")
	cases := []Case{{Truth: truth}, {Truth: incident.Truth{ID: "inc-02", HeldOut: true, Service: "payments", Cause: "config_error"}}}
	o := Options{Trials: 3, Parallel: 1, Path: path}

	if err := Run(t.Context(), []System{&fake{pauseAt: 3}}, cases, o); err != ErrPaused {
		t.Fatalf("want ErrPaused, got %v", err)
	}
	second := &fake{}
	if err := Run(t.Context(), []System{second}, cases, o); err != nil {
		t.Fatal(err)
	}
	if n := second.calls.Load(); n != 4 {
		t.Fatalf("resumed run made %d calls, want the 4 unfinished", n)
	}
	rs, err := Load(path)
	if err != nil || len(rs) != 6 {
		t.Fatalf("%d results, err %v", len(rs), err)
	}
	rows := Summarise(rs)
	if len(rows) != 2 || rows[0].Split != "dev" || rows[0].Runs != 3 || rows[0].Solved != 3 {
		t.Fatalf("rows %+v", rows)
	}
}

func TestLoadRejectsTornLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "r.jsonl")
	if err := os.WriteFile(path, []byte("{\"system\":\"agent\"}\n{\"sys"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("a torn line must be reported")
	}
}
