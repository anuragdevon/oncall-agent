package agent

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/model"
	"github.com/anuragdevon/oncall-agent/internal/store"
)

const (
	maxRepairs    = 3                // bad replies in a row before giving up
	maxFailures   = 4                // model errors in a row before pausing
	maxBackoff    = 30 * time.Second // also the longest rate limit waited out in place
	modelTimeout  = 5 * time.Minute
	toolTimeout   = 30 * time.Second
	replyPreview  = 400
	clockTooSmall = time.Millisecond
)

type runner struct {
	Deps
	lease *store.Lease
	st    *state
	proj  store.Projector
}

func (r *runner) record(ctx context.Context, p store.Payload) error {
	e, err := r.lease.Append(ctx, p)
	if err != nil {
		return err
	}
	r.st.apply(e)
	for _, ev := range r.proj.Next(e) {
		if r.Observe != nil {
			r.Observe(ev)
		}
	}
	return nil
}

// loop does whatever the journal says comes next, until the run stops.
func (r *runner) loop(ctx context.Context) error {
	for !r.st.stopped() {
		if ctx.Err() != nil {
			if cause := context.Cause(ctx); errors.Is(cause, store.ErrFenced) {
				return cause
			}
			return r.record(ctx, store.Paused{Status: string(StatusInterrupted), Reason: "the run was cancelled"})
		}
		if err := r.next(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (r *runner) next(ctx context.Context) error {
	st, b := r.st, r.st.started.Budget
	end := func(s Status, format string, args ...any) error {
		return r.record(ctx, store.Ended{Status: string(s), Reason: fmt.Sprintf(format, args...)})
	}
	switch {
	case st.reply != nil:
		return r.act(ctx)
	case st.remaining() < clockTooSmall:
		return end(StatusOutOfTime, "used its %s of working time", b.MaxWall)
	case st.pending != nil:
		return r.runTool(ctx)
	case st.rejects >= maxRepairs && st.lastStep():
		return end(StatusOutOfSteps, "reached %d steps without concluding", b.MaxSteps)
	case st.rejects >= maxRepairs:
		return end(StatusInvalidReplies, "%d replies in a row were unusable", st.rejects)
	case st.usage.InputTokens+st.usage.OutputTokens >= b.MaxTokens:
		return end(StatusOutOfTokens, "used %d of %d tokens", st.usage.InputTokens+st.usage.OutputTokens, b.MaxTokens)
	}
	return r.ask(ctx)
}

func (r *runner) ask(ctx context.Context) error {
	st := r.st
	if err := r.record(ctx, store.ModelIntent{Turn: st.turn + 1}); err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, min(st.remaining(), modelTimeout))
	defer cancel()
	start := time.Now()
	resp, err := r.Model.Complete(callCtx, agentapi.Request{
		System: st.started.System,
		Prompt: st.prompt(),
		Schema: actionSchema(st.started.Tools, st.started.Incident),
	})
	millis := time.Since(start).Milliseconds()
	switch {
	case err == nil:
		return r.record(ctx, store.ModelResult{Reply: string(resp.JSON), Usage: resp.Usage, Millis: millis})
	case ctx.Err() != nil:
		return nil // the loop records the interruption
	case model.KindOf(err) == model.BadReply:
		return r.record(ctx, store.ModelResult{Reply: string(resp.JSON), Problem: err.Error(), Usage: resp.Usage, Millis: millis})
	}
	kind := model.KindOf(err)
	if err := r.record(ctx, store.ModelFailed{Kind: string(kind), Error: err.Error(), Usage: resp.Usage, Millis: millis}); err != nil {
		return err
	}
	return r.afterFailure(ctx, kind, err)
}

func (r *runner) afterFailure(ctx context.Context, kind model.Kind, cause error) error {
	pause := func(s Status, until time.Time) error {
		return r.record(ctx, store.Paused{Status: string(s), Reason: cause.Error(), ResumeAfter: until})
	}
	if r.st.remaining() < clockTooSmall {
		return nil // the loop ends the run
	}
	var after time.Duration
	if e, ok := errors.AsType[*model.Error](cause); ok {
		after = e.RetryAfter
	}
	var until time.Time
	if after > 0 {
		until = time.Now().Add(after)
	}
	switch {
	case kind == model.Permanent:
		return pause(StatusModelError, time.Time{})
	case kind == model.RateLimited && (after == 0 || after > maxBackoff || r.st.failures >= maxFailures):
		return pause(StatusRateLimited, until)
	case after > maxBackoff:
		return pause(StatusModelUnavailable, until)
	case r.st.failures >= maxFailures:
		return pause(StatusModelUnavailable, time.Time{})
	}
	// Full jitter, so that parallel runs hitting the same limit don't return together.
	ceiling := min(maxBackoff, r.RetryBase<<(r.st.failures-1))
	wait := max(after, rand.N(ceiling)+1)
	select {
	case <-ctx.Done():
	case <-time.After(min(wait, r.st.remaining())):
	}
	return nil
}

// act turns the pending reply into exactly one journal entry: a rejection, a tool call to make,
// or the conclusion.
func (r *runner) act(ctx context.Context) error {
	st := r.st
	a, err := parseAction(st.reply)
	if err != nil {
		return r.record(ctx, store.Rejected{Action: a, Reason: err.Error()})
	}
	if a.Tool == concludeTool {
		rep, err := r.checkReport(a.Args)
		if err != nil {
			return r.record(ctx, store.Rejected{Action: a, Reason: err.Error()})
		}
		return r.record(ctx, store.Concluded{Step: st.steps + 1, Action: *a, Report: *rep})
	}
	if err := r.checkCall(a); err != nil {
		return r.record(ctx, store.Rejected{Action: a, Reason: err.Error()})
	}
	return r.record(ctx, store.ToolIntent{Step: st.steps + 1, Action: *a})
}

func (r *runner) runTool(ctx context.Context) error {
	p := r.st.pending
	callCtx, cancel := context.WithTimeout(ctx, min(r.st.remaining(), toolTimeout))
	defer cancel()
	start := time.Now()
	res := r.Tools.Call(callCtx, p.Action.Tool, p.Action.Args)
	if ctx.Err() != nil {
		return nil // the result may only reflect the cancellation; the call is repeated on resume
	}
	return r.record(ctx, store.ToolResult{Step: p.Step, Result: res, Millis: time.Since(start).Milliseconds()})
}
