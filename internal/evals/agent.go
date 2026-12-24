package evals

import (
	"context"
	"fmt"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/agent"
	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/incident"
	"github.com/anuragdevon/oncall-agent/internal/remedy"
	"github.com/anuragdevon/oncall-agent/internal/replay"
	"github.com/anuragdevon/oncall-agent/internal/store"
	"github.com/anuragdevon/oncall-agent/internal/tools"
)

// Agent runs the real loop, journal included. Label separates rounds, so a changed prompt never
// resumes a run made with the old one.
type Agent struct {
	Store *store.Store
	M     agentapi.Model
	Label string
}

func (Agent) Name() string    { return "agent" }
func (a Agent) Model() string { return a.M.Name() }

func (a Agent) Investigate(ctx context.Context, snap *incident.Snapshot, trial int) (Outcome, error) {
	id := fmt.Sprintf("%s-%s-%s-%d", a.Label, a.M.Name(), snap.Meta.ID, trial)
	d := AgentDeps(a.Store, a.M, snap)

	// The journal may hold this trial already, if an earlier eval was interrupted.
	runs, err := a.Store.Runs(ctx)
	if err != nil {
		return Outcome{}, err
	}
	var res *agent.Result
	known := false
	for _, r := range runs {
		known = known || r.ID == id
	}
	if known {
		res, err = agent.Resume(ctx, d, id)
	} else {
		res, err = agent.Run(ctx, d, agent.Options{RunID: id, Incident: snap.Meta})
	}
	if err != nil {
		return Outcome{RunID: id, Status: "setup"}, err
	}
	if res.Resumable() {
		return Outcome{}, fmt.Errorf("%w: %s: %s", ErrPaused, res.Status, res.Reason)
	}
	events, err := agent.Events(ctx, a.Store, id)
	if err != nil {
		return Outcome{}, err
	}
	return Outcome{Report: res.Report, Seen: Seen(events), Steps: res.Steps, Usage: res.Usage,
		RunID: id, Status: string(res.Status)}, nil
}

// AgentDeps wires the loop the same way for evals and for the command line.
func AgentDeps(s *store.Store, m agentapi.Model, snap *incident.Snapshot) agent.Deps {
	return agent.Deps{Store: s, Model: m, Tools: tools.New(snap), LeaseTTL: 15 * time.Second,
		CheckFix: func(f incident.Fix) error {
			if f.Kind == incident.FixNone {
				return nil
			}
			return remedy.Validate(f, *snap)
		}}
}

// Seen collects the evidence IDs shown to the agent during a run.
func Seen(events []replay.Event) map[string]bool {
	seen := map[string]bool{}
	for _, e := range events {
		if e.Result != nil {
			for _, id := range e.Result.Refs {
				seen[id] = true
			}
		}
	}
	return seen
}
