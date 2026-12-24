package model

import (
	"errors"
	"testing"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
)

func TestScriptedRepliesInOrderThenRunsOut(t *testing.T) {
	boom := &Error{Kind: Transient, Msg: "boom"}
	m := NewScripted("s", Reply{JSON: `{"a":1}`}, Reply{Err: boom})
	r, err := m.Complete(t.Context(), agentapi.Request{})
	if err != nil || string(r.JSON) != `{"a":1}` || r.Usage.OutputTokens == 0 {
		t.Fatalf("first reply = %+v, %v", r, err)
	}
	if _, err := m.Complete(t.Context(), agentapi.Request{}); !errors.Is(err, boom) {
		t.Fatalf("second reply: %v", err)
	}
	if _, err := m.Complete(t.Context(), agentapi.Request{}); KindOf(err) != Permanent {
		t.Fatalf("past the end: %v", err)
	}
}

func TestScriptedCanPickByRequest(t *testing.T) {
	m := NewScripted("s", Reply{JSON: `1`}, Reply{JSON: `2`})
	m.Pick = func(r agentapi.Request) int { return len(r.Prompt) }
	r, err := m.Complete(t.Context(), agentapi.Request{Prompt: "x"})
	if err != nil || string(r.JSON) != "2" {
		t.Fatalf("got %s, %v", r.JSON, err)
	}
}
