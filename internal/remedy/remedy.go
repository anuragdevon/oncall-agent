// Package remedy runs the fix an investigation proposed, once a person has approved it.
//
// The journal gets an intent before the fix is sent and an outcome after. If a crash leaves an
// intent without an outcome, the target is asked whether the fix ran; if it can't say, the fix
// is left alone and a person decides. Sending is therefore at-least-once, and it takes effect
// once only as far as the target honours the idempotency key.
package remedy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/incident"
	"github.com/anuragdevon/oncall-agent/internal/replay"
	"github.com/anuragdevon/oncall-agent/internal/store"
)

// Target is the live system a fix acts on.
//
// Plan says what the fix would do now, and names the system. Apply must refuse, with nothing done,
// if that no longer matches want. It must be idempotent by key: a second call with a key that already
// took effect does nothing. Applied must return an error, never a guess, when it can't tell; a fix
// that is half done or still running is such a case.
type Target interface {
	Plan(ctx context.Context, f incident.Fix) (incident.Plan, error)
	Apply(ctx context.Context, key string, f incident.Fix, want incident.Plan) error
	Applied(ctx context.Context, key string) (bool, error)
	Healthy(ctx context.Context) (bool, string, error)
}

type Deps struct {
	Store    *store.Store
	Target   Target // not needed to deny or settle
	Snapshot incident.Snapshot
	Observe  func(replay.Event)

	HealthEvery time.Duration // default 1s
	ClearFor    time.Duration // how long the alert must stay clear; default 40s
	HealthFor   time.Duration // when to give up; default 2m
	LeaseTTL    time.Duration // default 15s
}

type Status string

const (
	StatusRecovered    Status = "recovered"
	StatusNotRecovered Status = "not_recovered"
	StatusFailed       Status = "failed"      // the fix did not run; Execute may be called again
	StatusNeedsHuman   Status = "needs_human" // nobody can tell whether it ran; see Settle
)

type Outcome struct {
	Status Status
	Fix    incident.Fix
	Key    string
	Note   string
}

var (
	ErrNoFix        = errors.New("this run proposes no fix to run")
	ErrNotApproved  = errors.New("the fix has not been approved")
	ErrDifferentFix = errors.New("that is not the fix this run proposes")
	ErrAlreadySent  = errors.New("the fix has already been sent")
	ErrOtherTarget  = errors.New("the fix was approved for a different system")
	ErrPlanChanged  = errors.New("the system changed since you were asked, so the fix would now do something else")
	ErrNotInDoubt   = errors.New("the outcome of this fix is not in doubt")
)

const askTimeout = 10 * time.Second

// Approve records a person's approval of exactly fix, which must be the one the run proposes, doing
// exactly plan, which must be what they were shown.
func Approve(ctx context.Context, d Deps, runID string, fix incident.Fix, plan incident.Plan, by string) error {
	now, err := d.Target.Plan(ctx, fix)
	if err != nil {
		return err
	}
	if now != plan || plan.Target == "" {
		return ErrPlanChanged
	}
	return decide(ctx, d, runID, fix, plan, by, true)
}

// Deny records a refusal. It also withdraws an earlier approval, unless the fix was already sent.
func Deny(ctx context.Context, d Deps, runID string, fix incident.Fix, by string) error {
	return decide(ctx, d, runID, fix, incident.Plan{}, by, false)
}

func decide(ctx context.Context, d Deps, runID string, fix incident.Fix, plan incident.Plan, by string, approve bool) error {
	if strings.TrimSpace(by) == "" {
		return errors.New("a decision needs the name of the person making it")
	}
	s, err := open(ctx, d, runID)
	if err != nil {
		return err
	}
	defer s.close()
	if Key(runID, fix) != s.key {
		return ErrDifferentFix
	}
	if s.sent || s.applied {
		return ErrAlreadySent
	}
	if approve {
		if err := Validate(s.fix, d.Snapshot); err != nil {
			return err
		}
	}
	return s.record(store.Approval{Fix: s.fix, Key: s.key, Approved: approve, By: by, Plan: plan})
}

// Settle records a person's answer when a fix ended in needs_human. If they say it did not run,
// Execute may send it again.
func Settle(ctx context.Context, d Deps, runID string, applied bool, by string) error {
	if strings.TrimSpace(by) == "" {
		return errors.New("a decision needs the name of the person making it")
	}
	s, err := open(ctx, d, runID)
	if err != nil {
		return err
	}
	defer s.close()
	if s.doubt == "" {
		return ErrNotInDoubt
	}
	note := by + " checked: the fix did not run"
	if applied {
		note = by + " checked: the fix ran"
	}
	return s.record(store.FixResult{Key: s.key, Fix: s.fix, Applied: applied, Note: note})
}

// Execute sends the approved fix, if it hasn't been sent, and checks that the system recovered.
// It is safe to call again after a crash or an error.
func Execute(ctx context.Context, d Deps, runID string) (*Outcome, error) {
	s, err := open(ctx, d, runID)
	if err != nil {
		return nil, err
	}
	defer s.close()
	out, err := s.execute()
	if err != nil && ctx.Err() != nil && s.unfinished() {
		// Best effort: without this entry the next Execute only mistakes the cancel for a crash.
		_ = s.record(store.Paused{Status: "interrupted", Reason: "cancelled while fixing"})
	}
	return out, err
}

func (s *session) execute() (*Outcome, error) {
	if s.crashed() {
		note := "the fix was sent but its outcome was never recorded; asking the target"
		if s.applied {
			note = "the fix ran; checking recovery"
		}
		if err := s.record(store.Resumed{Crashed: true, Note: note}); err != nil {
			return nil, err
		}
	}
	if !s.applied {
		if out, err := s.apply(); out != nil || err != nil {
			return out, err
		}
	}
	// An unhealthy recheck isn't final: the system may have needed longer.
	if s.recheck == nil || !s.recheck.Healthy {
		if err := s.checkHealth(); err != nil {
			return nil, err
		}
	}
	status := StatusNotRecovered
	if s.recheck.Healthy {
		status = StatusRecovered
	}
	return s.outcome(status, s.recheck.Note), nil
}

// apply returns a nil outcome once the fix is known to have run.
func (s *session) apply() (*Outcome, error) {
	if !s.approved && !s.sent {
		return nil, ErrNotApproved
	}
	// Another system has never seen this key, so its "not applied" would prove nothing.
	if err := s.sameTarget(); err != nil {
		return nil, err
	}
	if s.sent {
		done, out, err := s.askTarget("after a crash")
		if done || out != nil || err != nil {
			return out, err
		}
	}
	if !s.approved {
		return nil, ErrNotApproved
	}
	if err := Validate(s.fix, s.Snapshot); err != nil {
		return nil, err
	}
	// The intent is fenced: a worker that has lost the run stops here, before touching anything.
	healthCtx, cancel := context.WithTimeout(s.ctx, askTimeout)
	clear, _, healthErr := s.Target.Healthy(healthCtx)
	cancel()
	if err := s.record(store.FixIntent{Key: s.key, Fix: s.fix, Plan: s.plan, AlreadyClear: clear && healthErr == nil}); err != nil {
		return nil, err
	}
	start := time.Now()
	applyErr := s.Target.Apply(s.ctx, s.key, s.fix, s.plan)
	if s.ctx.Err() != nil {
		return nil, context.Cause(s.ctx) // the outcome stays open and the next Execute asks
	}
	if applyErr == nil {
		return nil, s.record(store.FixResult{Key: s.key, Fix: s.fix, Applied: true,
			Note: describe(s.fix), Millis: time.Since(start).Milliseconds()})
	}
	// An error doesn't prove that nothing happened: the reply may have been lost on the way back.
	done, out, err := s.askTarget("after an error: " + applyErr.Error())
	if done || out != nil || err != nil {
		return out, err
	}
	note := "the fix did not run: " + applyErr.Error()
	if err := s.record(store.FixResult{Key: s.key, Fix: s.fix, Note: note}); err != nil {
		return nil, err
	}
	return s.outcome(StatusFailed, note), nil
}

func (s *session) sameTarget() error {
	ctx, cancel := context.WithTimeout(s.ctx, askTimeout)
	defer cancel()
	now, err := s.Target.Plan(ctx, s.fix)
	if err != nil {
		return fmt.Errorf("asking the system what the fix would do: %w", err)
	}
	if now.Target != s.plan.Target {
		return ErrOtherTarget
	}
	return nil
}

// askTarget finds out whether a sent fix took effect. An outcome means nobody can tell.
func (s *session) askTarget(when string) (done bool, _ *Outcome, _ error) {
	callCtx, cancel := context.WithTimeout(s.ctx, askTimeout)
	defer cancel()
	done, err := s.Target.Applied(callCtx, s.key)
	if s.ctx.Err() != nil {
		return false, nil, context.Cause(s.ctx)
	}
	if err != nil {
		reason := fmt.Sprintf("can't tell whether the fix ran (%s); not sending it again: %v", when, err)
		if err := s.record(store.NeedsHuman{Key: s.key, Reason: reason}); err != nil {
			return false, nil, err
		}
		return false, s.outcome(StatusNeedsHuman, reason), nil
	}
	if done {
		return true, nil, s.record(store.FixResult{Key: s.key, Fix: s.fix, Applied: true,
			Note: describe(s.fix) + " (confirmed by the target " + when + ")"})
	}
	return false, nil, nil
}

// checkHealth wants an unbroken clear spell, because some faults come and go: a leaking service looks
// healthy for a while after every crash.
func (s *session) checkHealth() error {
	start := time.Now()
	var since time.Time // when the current clear spell began
	healthy, note := false, ""
	for {
		callCtx, cancel := context.WithTimeout(s.ctx, askTimeout)
		ok, detail, err := s.Target.Healthy(callCtx)
		cancel()
		if s.ctx.Err() != nil {
			return context.Cause(s.ctx)
		}
		note = detail
		if err != nil {
			ok, note = false, "health check failed: "+err.Error()
		}
		switch {
		case !ok:
			since = time.Time{}
		case since.IsZero():
			since = time.Now()
		}
		healthy = ok && time.Since(since) >= s.ClearFor
		if healthy || time.Since(start) >= s.HealthFor {
			break
		}
		select {
		case <-s.ctx.Done():
			return context.Cause(s.ctx)
		case <-time.After(s.HealthEvery):
		}
	}
	switch {
	case healthy && s.clear:
		note = fmt.Sprintf("recovered: %s, clear for %s; it had already cleared before the fix, so this doesn't show the fix was the reason", note, s.ClearFor)
	case healthy:
		note = fmt.Sprintf("recovered: %s, clear for %s", note, s.ClearFor)
	case !since.IsZero():
		note = fmt.Sprintf("not recovered: clear only since %s ago: %s", time.Since(since).Round(time.Second), note)
	default:
		note = "not recovered: " + note
	}
	return s.record(store.Recheck{Healthy: healthy, Note: note, Millis: time.Since(start).Milliseconds()})
}

func describe(f incident.Fix) string {
	switch f.Kind {
	case incident.FixRollback:
		return "rolled back " + f.Service
	case incident.FixRestart:
		return "restarted " + f.Service
	}
	return fmt.Sprintf("set %s %s to %q", f.Service, f.Key, f.Value)
}
