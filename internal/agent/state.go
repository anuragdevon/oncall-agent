package agent

import (
	"fmt"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/store"
)

// state is everything the loop knows, folded from the journal by apply. The live loop updates it
// only by journaling an event and applying that event, so a resumed run can't differ from it.
type state struct {
	started store.Started
	turns   []turn // the transcript shown to the model
	folded  int    // turns before this index are shown shortened
	shown   int    // characters in turns, as shown

	seen  map[string]bool // evidence IDs the model was really shown
	steps int
	turn  int // replies received so far
	usage agentapi.Usage

	reply   *store.ModelResult // received, not yet acted on
	asking  bool               // a model call has no recorded outcome
	pending *store.ToolIntent  // a tool call has no recorded outcome

	rejects  int // in a row
	failures int // model errors in a row, in this process

	// active adds up the measured length of calls. Timestamps would also count time the computer slept.
	active time.Duration

	status      Status
	reason      string
	resumeAfter time.Time
	report      *agentapi.Report
}

type turn struct {
	step  int
	call  string // canonical tool and args; empty for a rejection
	full  string
	short string
}

func newState() *state { return &state{seen: map[string]bool{}} }

func (s *state) apply(e store.Event) {
	if s.report != nil {
		return // what follows a report is the fix's story, told by package remedy
	}
	switch d := e.Data.(type) {
	case store.Started:
		s.started = d
	case store.Resumed:
		s.status, s.reason, s.resumeAfter = "", "", time.Time{}
		s.failures = 0
	case store.Paused:
		s.status, s.reason, s.resumeAfter = Status(d.Status), d.Reason, d.ResumeAfter
	case store.Ended:
		s.status, s.reason = Status(d.Status), d.Reason
	case store.ModelIntent:
		s.asking = true
	case store.ModelFailed:
		s.asking = false
		s.failures++
		s.usage.Add(d.Usage)
		s.active += time.Duration(d.Millis) * time.Millisecond
	case store.ModelResult:
		s.asking = false
		s.failures = 0
		s.turn++
		s.reply = &d
		s.usage.Add(d.Usage)
		s.active += time.Duration(d.Millis) * time.Millisecond
	case store.Rejected:
		s.reply = nil
		s.rejects++
		text := renderRejection(d)
		s.add(turn{full: text, short: text})
	case store.ToolIntent:
		s.reply, s.pending = nil, &d
		s.rejects = 0
	case store.ToolResult:
		s.addResult(d)
		s.active += time.Duration(d.Millis) * time.Millisecond
		s.pending = nil
		s.steps++
	case store.Concluded:
		s.reply = nil
		s.steps++
		s.status, s.report = StatusConcluded, &d.Report
	}
}

func (s *state) addResult(d store.ToolResult) {
	if s.pending == nil {
		return
	}
	text, cut := capResult(d.Result.Text)
	refs := d.Result.Refs
	if cut {
		refs = visibleRefs(text, refs)
	}
	for _, id := range refs {
		s.seen[id] = true
	}
	a := s.pending.Action
	s.add(turn{
		step:  d.Step,
		call:  callKey(a),
		full:  renderStep(d.Step, a, text, d.Result.IsError),
		short: renderStep(d.Step, a, shorten(text, refs), d.Result.IsError),
	})
}

// add folds old results only once the transcript is long, and then several at a time: each fold
// changes the prompt's prefix and so throws the provider's cache away.
func (s *state) add(t turn) {
	s.turns = append(s.turns, t)
	s.shown += len(t.full)
	if s.shown <= compactAbove {
		return
	}
	for ; s.folded < len(s.turns)-keepWhole; s.folded++ {
		old := s.turns[s.folded]
		s.shown -= len(old.full) - len(old.short)
	}
}

// repeatOf finds an earlier identical call whose result the model can still read in full.
func (s *state) repeatOf(call string) (step int, ok bool) {
	for i := s.folded; i < len(s.turns); i++ {
		if s.turns[i].call == call {
			return s.turns[i].step, true
		}
	}
	return 0, false
}

func (s *state) stopped() bool { return s.status != "" }

func (s *state) resumable() bool {
	return !s.stopped() || s.result("").Resumable()
}

func (s *state) lastStep() bool { return s.steps >= s.started.Budget.MaxSteps-1 }

func (s *state) remaining() time.Duration { return s.started.Budget.MaxWall - s.active }

func (s *state) resumeNote() string {
	switch {
	case s.pending != nil:
		return fmt.Sprintf("step %d was cut off; running %s again, which is safe because tools only read", s.pending.Step, s.pending.Action.Tool)
	case s.reply != nil:
		return fmt.Sprintf("continuing at step %d with the model reply already in the journal", s.steps+1)
	case s.asking:
		return fmt.Sprintf("the model's reply for step %d was lost; asking again", s.steps+1)
	}
	return fmt.Sprintf("continuing at step %d", s.steps+1)
}

func (s *state) result(runID string) *Result {
	return &Result{
		RunID: runID, Status: s.status, Reason: s.reason, Report: s.report,
		Steps: s.steps, Usage: s.usage, ResumeAfter: s.resumeAfter,
	}
}
