// Package agent runs an investigation: the model picks one action per step, and this package
// validates it, runs it, journals it and decides when to stop.
//
// Every decision is a function of the journal, so a run killed at any moment continues in a new
// process as if nothing had happened. See state.go.
package agent

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/incident"
	"github.com/anuragdevon/oncall-agent/internal/replay"
	"github.com/anuragdevon/oncall-agent/internal/store"
)

type Status string

const (
	StatusConcluded Status = "concluded"

	// Ended without a report. These are final.
	StatusOutOfSteps     Status = "out_of_steps"
	StatusOutOfTokens    Status = "out_of_tokens"
	StatusOutOfTime      Status = "out_of_time"
	StatusInvalidReplies Status = "invalid_replies"

	// Paused. Resume continues from the same point.
	StatusRateLimited      Status = "rate_limited"
	StatusModelUnavailable Status = "model_unavailable" // kept failing in ways that usually pass
	StatusModelError       Status = "model_error"       // needs fixing first, such as a missing login
	StatusInterrupted      Status = "interrupted"       // the caller's context was cancelled
)

const (
	DefaultMaxSteps  = 14
	DefaultMaxTokens = 400_000
	DefaultMaxWall   = 15 * time.Minute
	DefaultLeaseTTL  = 15 * time.Second
)

// Deps is what a run needs from its host. Only Store, Model and Tools are required.
type Deps struct {
	Store *store.Store
	Model agentapi.Model
	Tools agentapi.Toolbox

	// CheckFix may refuse a proposed fix; its error is shown to the model. Kind and service are
	// always checked.
	CheckFix func(incident.Fix) error
	// Observe is called with each replay event as it happens, from the goroutine running the
	// loop. After a resume it sees only new events; Events returns them all.
	Observe func(replay.Event)

	LeaseTTL  time.Duration
	LeaseWait time.Duration // how long Resume waits for a dead worker's lease; default TTL + 5s
	RetryBase time.Duration // first backoff after a transient error; default 1s
}

type Options struct {
	RunID    string // default random
	Incident incident.Meta
	Budget   store.Budget // zero fields take the defaults
}

type Result struct {
	RunID       string
	Status      Status
	Reason      string           // why it stopped, unless it concluded
	Report      *agentapi.Report // only when concluded
	Steps       int
	Usage       agentapi.Usage
	ResumeAfter time.Time // for rate_limited, when known
}

func (r *Result) Resumable() bool {
	switch r.Status {
	case StatusRateLimited, StatusModelUnavailable, StatusModelError, StatusInterrupted:
		return true
	}
	return false
}

// Run starts an investigation and works until it concludes, ends or pauses. Those are all
// reported in Result; an error means the journal or the lease failed.
func Run(ctx context.Context, d Deps, o Options) (*Result, error) {
	if o.RunID == "" {
		o.RunID = "run-" + strings.ToLower(rand.Text()[:12])
	}
	if o.Budget.MaxSteps <= 0 {
		o.Budget.MaxSteps = DefaultMaxSteps
	}
	if o.Budget.MaxTokens <= 0 {
		o.Budget.MaxTokens = DefaultMaxTokens
	}
	if o.Budget.MaxWall <= 0 {
		o.Budget.MaxWall = DefaultMaxWall
	}
	if len(o.Incident.Services) == 0 {
		return nil, fmt.Errorf("incident %q lists no services", o.Incident.ID)
	}
	specs := d.Tools.Specs()
	err := d.Store.Create(ctx, o.RunID, store.Started{
		Model:    d.Model.Name(),
		Incident: o.Incident,
		System:   systemPrompt(specs, o.Incident),
		Tools:    specs,
		Budget:   o.Budget,
	})
	if err != nil {
		return nil, err
	}
	return drive(ctx, d, o.RunID, false)
}

// Resume continues a paused or crashed run. For a finished run it returns the result again.
func Resume(ctx context.Context, d Deps, runID string) (*Result, error) {
	st, err := load(ctx, d.Store, runID)
	if err != nil {
		return nil, err
	}
	if res := st.result(runID); st.stopped() && !res.Resumable() {
		return res, nil
	}
	if have := d.Model.Name(); have != st.started.Model {
		return nil, fmt.Errorf("run %s was started with %s and can't continue with %s", runID, st.started.Model, have)
	}
	return drive(ctx, d, runID, true)
}

// Events returns the run's history, including any approval and fix, ready for export.
func Events(ctx context.Context, s *store.Store, runID string) ([]replay.Event, error) {
	ev, err := s.Events(ctx, runID)
	if err != nil {
		return nil, err
	}
	return store.Project(ev), nil
}

// Load reports where a run stands without working on it. Status is empty if it was cut off or
// is still being worked on.
func Load(ctx context.Context, s *store.Store, runID string) (*Result, error) {
	st, err := load(ctx, s, runID)
	if err != nil {
		return nil, err
	}
	return st.result(runID), nil
}

func load(ctx context.Context, s *store.Store, runID string) (*state, error) {
	ev, err := s.Events(ctx, runID)
	if err != nil {
		return nil, err
	}
	st := newState()
	for _, e := range ev {
		st.apply(e)
	}
	return st, nil
}

func drive(ctx context.Context, d Deps, runID string, resume bool) (_ *Result, err error) {
	if d.LeaseTTL <= 0 {
		d.LeaseTTL = DefaultLeaseTTL
	}
	if d.LeaseWait <= 0 {
		d.LeaseWait = d.LeaseTTL + 5*time.Second
	}
	if d.RetryBase <= 0 {
		d.RetryBase = time.Second
	}
	lease, err := d.Store.AcquireWait(ctx, runID, d.LeaseTTL, d.LeaseWait)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, lease.Release(context.WithoutCancel(ctx))) }()

	// Read only once the lease is held: until then the previous worker may still be writing.
	ev, err := d.Store.Events(ctx, runID)
	if err != nil {
		return nil, err
	}
	r := &runner{Deps: d, lease: lease, st: newState()}
	for _, e := range ev {
		r.st.apply(e)
		r.proj.Next(e)
	}
	if resume && r.st.resumable() {
		if err := r.record(ctx, store.Resumed{Crashed: !r.st.stopped(), Note: r.st.resumeNote()}); err != nil {
			return nil, err
		}
	}
	ctx, stop := lease.Keep(ctx)
	defer stop()
	if err := r.loop(ctx); err != nil {
		return nil, err
	}
	return r.st.result(runID), nil
}
