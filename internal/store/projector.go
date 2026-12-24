package store

import (
	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/replay"
)

// Projector turns journal events into replay events, one at a time, so a live view and an
// exported file always agree.
type Projector struct {
	seq    int
	last   Event
	action *agentapi.Action
	// Cost of model calls not yet shown, including failed and rejected ones.
	usage  agentapi.Usage
	millis int64
}

// Project converts a whole journal.
func Project(events []Event) []replay.Event {
	var p Projector
	out := []replay.Event{}
	for _, e := range events {
		out = append(out, p.Next(e)...)
	}
	return out
}

func (p *Projector) Next(e Event) []replay.Event {
	prev := p.last
	p.last = e
	switch d := e.Data.(type) {
	case ModelResult:
		p.usage.Add(d.Usage)
		p.millis += d.Millis
	case ModelFailed:
		p.usage.Add(d.Usage)
		p.millis += d.Millis
	case Rejected:
		return p.emit(e, true, replay.Event{Kind: replay.KindRejected, Action: d.Action, Note: d.Reason})
	case ToolIntent:
		p.action = &d.Action
	case ToolResult:
		return p.emit(e, true, replay.Event{Kind: replay.KindStep, Action: p.action, Result: &d.Result, Millis: d.Millis})
	case Concluded:
		return p.emit(e, true, replay.Event{Kind: replay.KindStep, Action: &d.Action})
	case Resumed:
		var out []replay.Event
		if d.Crashed {
			// Nobody records their own death; the last event written is the closest known time.
			out = p.emit(prev, false, replay.Event{Kind: replay.KindCrash, Note: "the process died after its last journal entry"})
		}
		return append(out, p.emit(e, false, replay.Event{Kind: replay.KindResume, Note: d.Note})...)
	case Approval:
		note := "denied by " + d.By
		if d.Approved {
			note = "approved by " + d.By
		}
		return p.emit(e, false, replay.Event{Kind: replay.KindApproval, Note: note})
	case FixResult:
		if !d.Applied {
			return p.emit(e, false, replay.Event{Kind: replay.KindRejected, Note: d.Note, Millis: d.Millis})
		}
		return p.emit(e, false, replay.Event{Kind: replay.KindFix, Note: d.Note, Millis: d.Millis})
	case NeedsHuman:
		return p.emit(e, false, replay.Event{Kind: replay.KindRejected, Note: d.Reason})
	case Recheck:
		return p.emit(e, false, replay.Event{Kind: replay.KindRecheck, Note: d.Note, Millis: d.Millis})
	}
	return nil
}

func (p *Projector) emit(at Event, charge bool, e replay.Event) []replay.Event {
	p.seq++
	e.Seq, e.At = p.seq, at.At
	if charge {
		u := p.usage
		e.Usage = &u
		e.Millis += p.millis
		p.usage, p.millis = agentapi.Usage{}, 0
	}
	return []replay.Event{e}
}
