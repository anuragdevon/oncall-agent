package store

import (
	"testing"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/incident"
	"github.com/anuragdevon/oncall-agent/internal/replay"
)

func TestProjectTurnsJournalIntoReplay(t *testing.T) {
	act := agentapi.Action{Thought: "look", Tool: "logs"}
	use := func(n int) agentapi.Usage { return agentapi.Usage{InputTokens: n} }
	data := []Payload{
		Started{},
		ModelIntent{Turn: 1},
		ModelFailed{Kind: "transient", Usage: use(1)},
		ModelIntent{Turn: 1},
		ModelResult{Usage: use(10), Millis: 5},
		Rejected{Reason: "unknown tool"},
		ModelIntent{Turn: 2},
		ModelResult{Usage: use(20), Millis: 7},
		ToolIntent{Step: 1, Action: act},
		Resumed{Crashed: true, Note: "re-running logs"},
		ToolResult{Step: 1, Result: agentapi.ToolResult{Text: "ok"}, Millis: 3},
		Paused{Status: "rate_limited"},
		Resumed{Note: "asking again"},
		ModelResult{Usage: use(30)},
		Concluded{Step: 2, Action: agentapi.Action{Tool: "conclude"}},
		Approval{Approved: true, By: "ana"},
		FixIntent{Key: "k"},
		FixResult{Key: "k", Applied: true, Fix: incident.Fix{Kind: incident.FixRestart}},
		Recheck{Healthy: true, Note: "ok"},
	}
	var events []Event
	for i, d := range data {
		events = append(events, Event{Seq: i + 1, At: time.Unix(int64(i), 0), Data: d})
	}
	got := Project(events)

	want := []replay.Kind{replay.KindRejected, replay.KindCrash, replay.KindResume, replay.KindStep,
		replay.KindResume, replay.KindStep, replay.KindApproval, replay.KindFix, replay.KindRecheck}
	if len(got) != len(want) {
		t.Fatalf("got %d events: %+v", len(got), got)
	}
	total := 0
	for i, e := range got {
		if e.Kind != want[i] || e.Seq != i+1 {
			t.Errorf("event %d = seq %d %s, want %s", i, e.Seq, e.Kind, want[i])
		}
		if e.Usage != nil {
			total += e.Usage.InputTokens
		}
	}
	if total != 61 {
		t.Errorf("usage across events = %d, want 61 (failed calls included)", total)
	}
	step := got[3]
	if step.Action.Tool != "logs" || step.Result.Text != "ok" || step.Millis != 10 {
		t.Errorf("step = %+v", step)
	}
	if got[5].Result != nil {
		t.Error("a conclusion has no tool result")
	}
}
