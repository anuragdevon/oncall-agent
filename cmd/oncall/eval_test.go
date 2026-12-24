package main

import (
	"testing"

	"github.com/anuragdevon/oncall-agent/internal/replay"
)

func TestHideApprover(t *testing.T) {
	ev := []replay.Event{
		{Kind: replay.KindApproval, Note: "approved by jsmith"},
		{Kind: replay.KindApproval, Note: "denied by jsmith"},
		{Kind: replay.KindApproval, Note: "approved by demo-script"},
		{Kind: replay.KindFix, Note: "rolled back payments"},
	}
	hideApprover(ev)
	for i, want := range []string{"approved by a person", "denied by a person", "approved by demo-script", "rolled back payments"} {
		if ev[i].Note != want {
			t.Errorf("%d: %q", i, ev[i].Note)
		}
	}
}
