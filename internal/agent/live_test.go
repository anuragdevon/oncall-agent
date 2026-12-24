package agent

import (
	"context"
	"os"
	"testing"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/model"
	"github.com/anuragdevon/oncall-agent/internal/replay"
	"github.com/anuragdevon/oncall-agent/internal/store"
)

// capped keeps the live test from ever making more than n real calls.
type capped struct {
	agentapi.Model
	n int
}

func (c *capped) Complete(ctx context.Context, r agentapi.Request) (agentapi.Response, error) {
	if c.n--; c.n < 0 {
		return agentapi.Response{}, &model.Error{Kind: model.Permanent, Msg: "the live test's call limit was reached"}
	}
	return c.Model.Complete(ctx, r)
}

func TestLiveLoopWithClaudeCode(t *testing.T) {
	if os.Getenv("ONCALL_LIVE_CLI") == "" {
		t.Skip("set ONCALL_LIVE_CLI=1 to call the installed claude (at most 3 calls)")
	}
	d, tools := deps(t, &capped{Model: &model.ClaudeCLI{Model: model.Haiku}, n: 3})
	res := run(t, d, Options{Budget: store.Budget{MaxSteps: 3}})
	for _, e := range events(t, d) {
		if e.Action != nil {
			t.Logf("%s %s %s %s %+v", e.Kind, e.Action.Tool, e.Action.Args, e.Note, *e.Usage)
		}
	}
	t.Logf("status %s: %s", res.Status, res.Reason)
	// How well the model reasons isn't under test; that it can speak the protocol is.
	if len(tools.calls) == 0 {
		t.Error("the model never made a valid tool call")
	}
	for _, e := range events(t, d) {
		if e.Kind == replay.KindRejected && e.Action == nil {
			t.Errorf("unreadable reply: %s", e.Note)
		}
	}
}
