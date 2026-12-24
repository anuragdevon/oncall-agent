package remedy

import (
	"context"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/incident"
	"github.com/anuragdevon/oncall-agent/internal/store"
)

// session holds the run's lease and the fix's state, folded from the journal.
type session struct {
	Deps
	ctx   context.Context
	lease *store.Lease
	proj  store.Projector
	close func()

	fix incident.Fix
	key string

	plan  incident.Plan // what the person approved
	clear bool          // the alert had cleared before the fix was sent

	approved bool
	sent     bool   // an intent has no known outcome
	doubt    string // set when the target couldn't say either
	applied  bool
	stopped  bool // the last pause was orderly: cancelled, or settled by a person
	recheck  *store.Recheck
}

func open(ctx context.Context, d Deps, runID string) (*session, error) {
	if d.HealthEvery <= 0 {
		d.HealthEvery = time.Second
	}
	if d.HealthFor <= 0 {
		d.HealthFor = 2 * time.Minute
	}
	if d.ClearFor <= 0 {
		d.ClearFor = 40 * time.Second
	}
	if d.LeaseTTL <= 0 {
		d.LeaseTTL = 15 * time.Second
	}
	lease, err := d.Store.AcquireWait(ctx, runID, d.LeaseTTL, d.LeaseTTL+5*time.Second)
	if err != nil {
		return nil, err
	}
	release := func() { _ = lease.Release(context.WithoutCancel(ctx)) } // it expires anyway
	events, err := d.Store.Events(ctx, runID)
	if err != nil {
		release()
		return nil, err
	}
	s := &session{Deps: d, lease: lease}
	for _, e := range events {
		if c, ok := e.Data.(store.Concluded); ok {
			s.fix, s.key = c.Report.Fix, Key(runID, c.Report.Fix)
		}
		s.proj.Next(e)
		s.fold(e.Data)
	}
	if s.key == "" || s.fix.Kind == incident.FixNone {
		release()
		return nil, ErrNoFix
	}
	keep, stop := lease.Keep(ctx)
	s.ctx = keep
	s.close = func() { stop(); release() }
	return s, nil
}

// fold updates the state from one journal event. It ignores entries for any key but this fix's
// own, which is what binds an approval to one exact fix.
func (s *session) fold(p store.Payload) {
	s.stopped = false
	switch d := p.(type) {
	case store.Paused:
		s.stopped = true
	case store.Approval:
		if d.Key == s.key {
			s.approved, s.plan = d.Approved, d.Plan
		}
	case store.FixIntent:
		if d.Key == s.key {
			s.sent, s.doubt, s.clear = true, "", d.AlreadyClear
		}
	case store.NeedsHuman:
		if d.Key == s.key {
			s.doubt = d.Reason
		}
	case store.FixResult:
		if d.Key == s.key {
			s.stopped = s.doubt != ""
			s.sent, s.doubt, s.applied = false, "", d.Applied
		}
	case store.Recheck:
		s.recheck = &d
	}
}

func (s *session) record(p store.Payload) error {
	e, err := s.lease.Append(s.ctx, p)
	if err != nil {
		return err
	}
	s.fold(e.Data)
	for _, ev := range s.proj.Next(e) {
		if s.Observe != nil {
			s.Observe(ev)
		}
	}
	return nil
}

// crashed reports work that an earlier process started and never finished.
func (s *session) crashed() bool {
	return s.unfinished() && !s.stopped && s.doubt == ""
}

func (s *session) unfinished() bool {
	return s.sent || s.applied && s.recheck == nil
}

func (s *session) outcome(st Status, note string) *Outcome {
	return &Outcome{Status: st, Fix: s.fix, Key: s.key, Note: note}
}
