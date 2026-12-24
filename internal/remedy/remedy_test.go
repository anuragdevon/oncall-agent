package remedy

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/agent"
	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/incident"
	"github.com/anuragdevon/oncall-agent/internal/replay"
	"github.com/anuragdevon/oncall-agent/internal/store"
)

var snap = incident.Snapshot{
	Meta: incident.Meta{Services: []incident.Service{{Name: "web"}, {Name: "db"}}},
	Deploys: []incident.Deploy{
		{ID: "D1", Service: "web", Version: "v2", Prev: "v1"},
	},
	Config: incident.Config{Current: map[string]map[string]string{"db": {"pool_size": "2"}}},
}

var restart = incident.Fix{Kind: incident.FixRestart, Service: "db", Reason: "stuck"}

var plan = incident.Plan{Target: "shop-1", From: "2", To: "1"}

// fakeTarget doesn't deduplicate by key, so a double apply is visible.
type fakeTarget struct {
	applies    []string
	applyErr   error
	applyLands bool // the fix takes effect even though Apply returns applyErr
	appliedErr error
	health     []bool // consumed one per check; the last one repeats
	onApply    func()
	plan       incident.Plan
}

func (f *fakeTarget) Plan(context.Context, incident.Fix) (incident.Plan, error) { return f.plan, nil }

func (f *fakeTarget) Apply(_ context.Context, key string, _ incident.Fix, _ incident.Plan) error {
	if f.onApply != nil {
		f.onApply()
	}
	if f.applyErr == nil || f.applyLands {
		f.applies = append(f.applies, key)
	}
	return f.applyErr
}

func (f *fakeTarget) Applied(_ context.Context, key string) (bool, error) {
	if f.appliedErr != nil {
		return false, f.appliedErr
	}
	for _, k := range f.applies {
		if k == key {
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeTarget) Healthy(context.Context) (bool, string, error) {
	h := f.health[0]
	if len(f.health) > 1 {
		f.health = f.health[1:]
	}
	return h, "error rate", nil
}

func setup(t *testing.T, fix incident.Fix) (Deps, *fakeTarget) {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "j.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Create(t.Context(), "r1", store.Started{}); err != nil {
		t.Fatal(err)
	}
	put(t, s, store.Concluded{Report: agentapi.Report{Service: "db", Fix: fix}})
	target := &fakeTarget{health: []bool{true}, plan: plan}
	return Deps{Store: s, Target: target, Snapshot: snap, HealthEvery: time.Millisecond, ClearFor: 3 * time.Millisecond, HealthFor: 200 * time.Millisecond}, target
}

func put(t *testing.T, s *store.Store, ps ...store.Payload) {
	t.Helper()
	l, err := s.Acquire(t.Context(), "r1", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if _, err := l.Append(t.Context(), p); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Release(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestApprovedFixRunsAndIsRechecked(t *testing.T) {
	d, target := setup(t, restart)
	target.health = []bool{false, true, false, true, true}
	var seen []string
	d.Observe = func(e replay.Event) { seen = append(seen, string(e.Kind)) }
	if err := Approve(t.Context(), d, "r1", restart, plan, "ana"); err != nil {
		t.Fatal(err)
	}
	out, err := Execute(t.Context(), d, "r1")
	if err != nil || out.Status != StatusRecovered {
		t.Fatalf("outcome = %+v, %v", out, err)
	}
	if len(target.applies) != 1 || target.applies[0] != Key("r1", restart) {
		t.Errorf("applies = %v", target.applies)
	}
	if got := strings.Join(seen, " "); got != "approval fix recheck" {
		t.Errorf("observed %s", got)
	}
	if out, err = Execute(t.Context(), d, "r1"); err != nil || out.Status != StatusRecovered || len(target.applies) != 1 {
		t.Errorf("second Execute = %+v, %v, applies %v", out, err, target.applies)
	}
}

func TestNothingRunsWithoutApproval(t *testing.T) {
	other := incident.Fix{Kind: incident.FixRestart, Service: "web"}
	tests := map[string]func(t *testing.T, d Deps){
		"no decision": func(*testing.T, Deps) {},
		"denied":      func(t *testing.T, d Deps) { must(t, Deny(t.Context(), d, "r1", restart, "ana")) },
		"approval withdrawn": func(t *testing.T, d Deps) {
			must(t, Approve(t.Context(), d, "r1", restart, plan, "ana"))
			must(t, Deny(t.Context(), d, "r1", restart, "bo"))
		},
		"another fix approved": func(t *testing.T, d Deps) {
			if err := Approve(t.Context(), d, "r1", other, plan, "ana"); !errors.Is(err, ErrDifferentFix) {
				t.Errorf("approving a fix nobody proposed: %v", err)
			}
			// Even an approval forced into the journal must not carry over.
			put(t, d.Store, store.Approval{Fix: other, Key: Key("r1", other), Approved: true})
		},
		"approval from another run": func(t *testing.T, d Deps) {
			put(t, d.Store, store.Approval{Fix: restart, Key: Key("r2", restart), Approved: true})
		},
	}
	for name, decide := range tests {
		t.Run(name, func(t *testing.T) {
			d, target := setup(t, restart)
			decide(t, d)
			if _, err := Execute(t.Context(), d, "r1"); !errors.Is(err, ErrNotApproved) {
				t.Errorf("err = %v, want ErrNotApproved", err)
			}
			if len(target.applies) != 0 {
				t.Error("the fix ran")
			}
		})
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestApprovalNeedsAName(t *testing.T) {
	d, _ := setup(t, restart)
	if err := Approve(t.Context(), d, "r1", restart, plan, " "); err == nil {
		t.Error("an anonymous approval was accepted")
	}
}

func TestAfterACrashTheTargetIsAskedFirst(t *testing.T) {
	key := Key("r1", restart)
	tests := map[string]struct {
		landed  bool
		err     error
		status  Status
		applies int
	}{
		"it had run":      {true, nil, StatusRecovered, 1},
		"it had not":      {false, nil, StatusRecovered, 1},
		"nobody can tell": {false, errors.New("shop unreachable"), StatusNeedsHuman, 0},
		"ran, can't tell": {true, errors.New("shop unreachable"), StatusNeedsHuman, 1},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			d, target := setup(t, restart)
			must(t, Approve(t.Context(), d, "r1", restart, plan, "ana"))
			put(t, d.Store, store.FixIntent{Key: key, Fix: restart})
			if tt.landed {
				target.applies = []string{key}
			}
			target.appliedErr = tt.err
			out, err := Execute(t.Context(), d, "r1")
			if err != nil || out.Status != tt.status || len(target.applies) != tt.applies {
				t.Fatalf("outcome = %+v, %v, applies %v", out, err, target.applies)
			}
		})
	}
}

func TestAPersonCanSettleAnUnknownOutcome(t *testing.T) {
	for _, applied := range []bool{true, false} {
		d, target := setup(t, restart)
		must(t, Approve(t.Context(), d, "r1", restart, plan, "ana"))
		target.applyErr, target.appliedErr = errors.New("timeout"), errors.New("down")
		if err := Settle(t.Context(), d, "r1", applied, "ana"); err == nil {
			t.Error("settled a fix that was never in doubt")
		}
		if out, err := Execute(t.Context(), d, "r1"); err != nil || out.Status != StatusNeedsHuman {
			t.Fatalf("outcome = %+v, %v", out, err)
		}
		must(t, Settle(t.Context(), d, "r1", applied, "ana"))
		target.applyErr = nil // appliedErr stays: the person's word replaces it
		out, err := Execute(t.Context(), d, "r1")
		if err != nil || out.Status != StatusRecovered {
			t.Fatalf("applied=%v: outcome = %+v, %v", applied, out, err)
		}
		want := 1
		if applied {
			want = 0
		}
		if len(target.applies) != want {
			t.Errorf("applied=%v: ran %d times, want %d", applied, len(target.applies), want)
		}
	}
}

func TestFailedApplyIsCheckedNotAssumed(t *testing.T) {
	d, target := setup(t, restart)
	must(t, Approve(t.Context(), d, "r1", restart, plan, "ana"))
	target.applyErr = errors.New("connection reset")
	out, err := Execute(t.Context(), d, "r1")
	if err != nil || out.Status != StatusFailed || !strings.Contains(out.Note, "connection reset") {
		t.Fatalf("outcome = %+v, %v", out, err)
	}
	target.applyLands = true
	if out, err = Execute(t.Context(), d, "r1"); err != nil || out.Status != StatusRecovered || len(target.applies) != 1 {
		t.Fatalf("an error after the fix landed: %+v, %v", out, err)
	}
}

func TestFixThatDoesNotHelpIsReported(t *testing.T) {
	d, target := setup(t, restart)
	target.health = []bool{false}
	d.HealthFor = 20 * time.Millisecond
	must(t, Approve(t.Context(), d, "r1", restart, plan, "ana"))
	out, err := Execute(t.Context(), d, "r1")
	if err != nil || out.Status != StatusNotRecovered || !strings.Contains(out.Note, "error rate") {
		t.Fatalf("outcome = %+v, %v", out, err)
	}
}

// A crash-looping service looks fine between crashes, so short clear spells must not count.
func TestAFlickeringSystemHasNotRecovered(t *testing.T) {
	d, target := setup(t, restart)
	target.health = nil
	for range 500 {
		target.health = append(target.health, true, true, true, false)
	}
	d.ClearFor, d.HealthFor = time.Second, 100*time.Millisecond
	must(t, Approve(t.Context(), d, "r1", restart, plan, "ana"))
	if out, err := Execute(t.Context(), d, "r1"); err != nil || out.Status != StatusNotRecovered {
		t.Fatalf("outcome = %+v, %v", out, err)
	}
	// It isn't final: asking again checks again, without sending the fix again.
	target.health, d.ClearFor = []bool{true}, 3*time.Millisecond
	if out, err := Execute(t.Context(), d, "r1"); err != nil || out.Status != StatusRecovered || len(target.applies) != 1 {
		t.Fatalf("later: %+v, %v, applies %v", out, err, target.applies)
	}
}

func TestRecoveryBeforeTheFixIsNotCredited(t *testing.T) {
	d, _ := setup(t, restart)
	must(t, Approve(t.Context(), d, "r1", restart, plan, "ana"))
	if out, err := Execute(t.Context(), d, "r1"); err != nil || !strings.Contains(out.Note, "already cleared before the fix") {
		t.Fatalf("outcome = %+v, %v", out, err)
	}
}

func TestAnApprovalBelongsToOneSystemAndOneChange(t *testing.T) {
	other := incident.Plan{Target: "shop-2", From: "2", To: "1"}
	for _, sent := range []bool{false, true} {
		d, target := setup(t, restart)
		must(t, Approve(t.Context(), d, "r1", restart, plan, "ana"))
		if sent {
			put(t, d.Store, store.FixIntent{Key: Key("r1", restart), Fix: restart, Plan: plan})
		}
		target.plan = other
		if _, err := Execute(t.Context(), d, "r1"); !errors.Is(err, ErrOtherTarget) || len(target.applies) != 0 {
			t.Errorf("sent=%v: err = %v, applies %v", sent, err, target.applies)
		}
	}
	d, target := setup(t, restart)
	target.plan.From = "3" // released while the person was reading
	if err := Approve(t.Context(), d, "r1", restart, plan, "ana"); !errors.Is(err, ErrPlanChanged) {
		t.Errorf("approved something they weren't shown: %v", err)
	}
}

func TestCancelledDuringApplyLeavesTheQuestionOpen(t *testing.T) {
	d, target := setup(t, restart)
	must(t, Approve(t.Context(), d, "r1", restart, plan, "ana"))
	ctx, cancel := context.WithCancel(t.Context())
	target.applyErr, target.applyLands, target.onApply = context.Canceled, true, cancel
	if _, err := Execute(ctx, d, "r1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	target.applyErr, target.onApply = nil, nil
	out, err := Execute(t.Context(), d, "r1")
	if err != nil || out.Status != StatusRecovered || len(target.applies) != 1 {
		t.Fatalf("outcome = %+v, %v, applies %v", out, err, target.applies)
	}
}

func TestNothingToRun(t *testing.T) {
	d, _ := setup(t, incident.Fix{Kind: incident.FixNone})
	if _, err := Execute(t.Context(), d, "r1"); !errors.Is(err, ErrNoFix) {
		t.Errorf("fix none: %v", err)
	}
	must(t, d.Store.Create(t.Context(), "r2", store.Started{}))
	if _, err := Execute(t.Context(), d, "r2"); !errors.Is(err, ErrNoFix) {
		t.Errorf("no report: %v", err)
	}
}

func TestValidate(t *testing.T) {
	fix := func(kind incident.FixKind, svc, key, val string) incident.Fix {
		return incident.Fix{Kind: kind, Service: svc, Key: key, Value: val}
	}
	tests := []struct {
		fix  incident.Fix
		want string // empty means valid
	}{
		{fix("rollback", "web", "", ""), ""},
		{fix("restart", "db", "", ""), ""},
		{fix("set_config", "db", "pool_size", "20"), ""},
		{fix("rollback", "db", "", ""), "no deploy"},
		{fix("restart", "moon", "", ""), "moon"},
		{fix("restart", "db", "pool_size", ""), "takes no key"},
		{fix("set_config", "db", "colour", "red"), "colour"},
		{fix("set_config", "web", "pool_size", "1"), "pool_size"},
		{fix("set_config", "db", "pool_size", ""), "value"},
		{fix("set_config", "db", "pool_size", "2"), "already"},
		{fix("none", "", "", ""), "nothing to run"},
		{fix("rm -rf", "db", "", ""), "rm -rf"},
	}
	for _, tt := range tests {
		err := Validate(tt.fix, snap)
		if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%+v: got %v, want %q", tt.fix, err, tt.want)
		}
	}
}

func TestInvalidFixIsNeverApprovedOrRun(t *testing.T) {
	bad := incident.Fix{Kind: incident.FixRestart, Service: "moon"}
	d, target := setup(t, bad)
	if err := Approve(t.Context(), d, "r1", bad, plan, "ana"); err == nil {
		t.Error("approved")
	}
	put(t, d.Store, store.Approval{Fix: bad, Key: Key("r1", bad), Approved: true})
	if _, err := Execute(t.Context(), d, "r1"); err == nil || len(target.applies) != 0 {
		t.Errorf("ran: %v", err)
	}
}

func TestKeyDependsOnRunAndEffect(t *testing.T) {
	a := incident.Fix{Kind: "set_config", Service: "db", Key: "ab", Value: "c"}
	b := a
	b.Reason = "worded differently"
	c := incident.Fix{Kind: "set_config", Service: "db", Key: "a", Value: "bc"}
	if Key("r1", a) != Key("r1", b) {
		t.Error("the wording of the reason changed the key")
	}
	if Key("r1", a) == Key("r1", c) || Key("r1", a) == Key("r2", a) {
		t.Error("different fixes or runs share a key")
	}
}

func TestDecisionsCloseOnceTheFixIsSent(t *testing.T) {
	d, _ := setup(t, restart)
	must(t, Approve(t.Context(), d, "r1", restart, plan, "ana"))
	if _, err := Execute(t.Context(), d, "r1"); err != nil {
		t.Fatal(err)
	}
	if err := Deny(t.Context(), d, "r1", restart, "bo"); !errors.Is(err, ErrAlreadySent) {
		t.Errorf("err = %v, want ErrAlreadySent", err)
	}
}

func TestOnlyRealCrashesAreShownAsCrashes(t *testing.T) {
	export := func(d Deps) string {
		ev, err := agent.Events(t.Context(), d.Store, "r1")
		must(t, err)
		var out []string
		for _, e := range ev {
			out = append(out, string(e.Kind))
		}
		return strings.Join(out, " ")
	}
	t.Run("cancelled", func(t *testing.T) {
		d, target := setup(t, restart)
		must(t, Approve(t.Context(), d, "r1", restart, plan, "ana"))
		ctx, cancel := context.WithCancel(t.Context())
		target.onApply = cancel
		if _, err := Execute(ctx, d, "r1"); err == nil {
			t.Fatal("cancel ignored")
		}
		target.onApply = nil
		_, err := Execute(t.Context(), d, "r1")
		must(t, err)
		if got := export(d); got != "step approval fix recheck" {
			t.Errorf("events: %s", got)
		}
	})
	t.Run("settled by a person", func(t *testing.T) {
		d, target := setup(t, restart)
		must(t, Approve(t.Context(), d, "r1", restart, plan, "ana"))
		target.applyErr, target.appliedErr = errors.New("timeout"), errors.New("down")
		_, err := Execute(t.Context(), d, "r1")
		must(t, err)
		must(t, Settle(t.Context(), d, "r1", true, "ana"))
		_, err = Execute(t.Context(), d, "r1")
		must(t, err)
		if got := export(d); got != "step approval rejected fix recheck" {
			t.Errorf("events: %s", got)
		}
	})
	t.Run("crashed", func(t *testing.T) {
		d, _ := setup(t, restart)
		must(t, Approve(t.Context(), d, "r1", restart, plan, "ana"))
		put(t, d.Store, store.FixIntent{Key: Key("r1", restart), Fix: restart})
		_, err := Execute(t.Context(), d, "r1")
		must(t, err)
		if got := export(d); got != "step approval crash resume fix recheck" {
			t.Errorf("events: %s", got)
		}
	})
}

func TestTheFixPhaseDoesNotReopenTheInvestigation(t *testing.T) {
	d, _ := setup(t, restart)
	must(t, Approve(t.Context(), d, "r1", restart, plan, "ana"))
	put(t, d.Store, store.FixIntent{Key: Key("r1", restart), Fix: restart})
	_, err := Execute(t.Context(), d, "r1") // journals a crash and a resume
	must(t, err)
	res, err := agent.Load(t.Context(), d.Store, "r1")
	if err != nil || res.Status != agent.StatusConcluded || res.Report == nil {
		t.Errorf("the run reads as %+v, %v", res, err)
	}
}
