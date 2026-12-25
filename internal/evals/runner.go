package evals

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/incident"
	mdl "github.com/anuragdevon/oncall-agent/internal/model"
	"github.com/anuragdevon/oncall-agent/internal/replay"
)

// ErrPaused means the model provider refused more work for now. The runner stops cleanly and
// the trial isn't recorded, so a later run retries it.
var ErrPaused = errors.New("model provider paused us")

// Outcome is what a system produced for one incident.
type Outcome struct {
	Report *agentapi.Report
	Seen   map[string]bool
	Steps  int
	Usage  agentapi.Usage
	RunID  string
	Status string // why there is no report, when there isn't one
}

type System interface {
	Name() string // "agent" or "baseline"
	Model() string
	Investigate(ctx context.Context, snap *incident.Snapshot, trial int) (Outcome, error)
}

type Case struct {
	Snap  *incident.Snapshot
	Truth incident.Truth
}

// Result is one line of the results file.
type Result struct {
	System     string           `json:"system"`
	Model      string           `json:"model"`
	IncidentID string           `json:"incident_id"`
	Trial      int              `json:"trial"`
	HeldOut    bool             `json:"held_out"`
	Score      replay.Score     `json:"score"`
	Report     *agentapi.Report `json:"report,omitempty"`
	Error      string           `json:"error,omitempty"`
	Steps      int              `json:"steps"`
	Usage      agentapi.Usage   `json:"usage"`
	Millis     int64            `json:"millis"`
	RunID      string           `json:"run_id,omitempty"`
}

func (r Result) key() string {
	return fmt.Sprintf("%s|%s|%s|%d", r.System, r.Model, r.IncidentID, r.Trial)
}

type Options struct {
	Trials   int
	Parallel int
	Path     string // JSONL, appended to; finished trials are skipped
	Progress func(Result)
}

// Run evaluates every system on every case. Each finished trial is synced to disk, so an
// interrupted run loses only the trials in flight.
func Run(ctx context.Context, systems []System, cases []Case, o Options) error {
	done, err := Load(o.Path)
	if err != nil {
		return err
	}
	have := make(map[string]bool, len(done))
	for _, r := range done {
		have[r.key()] = true
	}
	f, err := os.OpenFile(o.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()

	type job struct {
		sys   System
		c     Case
		trial int
	}
	var jobs []job
	// Trials are the outer loop, so an early stop leaves balanced coverage.
	for t := 1; t <= o.Trials; t++ {
		for _, c := range cases {
			for _, s := range systems {
				k := Result{System: s.Name(), Model: s.Model(), IncidentID: c.Truth.ID, Trial: t}.key()
				if !have[k] {
					jobs = append(jobs, job{s, c, t})
				}
			}
		}
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	ch := make(chan job)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for range max(1, o.Parallel) {
		wg.Go(func() {
			for j := range ch {
				begin := time.Now()
				out, err := j.sys.Investigate(ctx, j.c.Snap, j.trial)
				// An error means the trial couldn't be run, which says nothing about the system.
				if err != nil || ctx.Err() != nil {
					cancel(err)
					continue
				}
				res := Result{
					System: j.sys.Name(), Model: j.sys.Model(), IncidentID: j.c.Truth.ID, Trial: j.trial,
					HeldOut: j.c.Truth.HeldOut, Score: Grade(out.Report, j.c.Truth, out.Seen),
					Report: out.Report, Steps: out.Steps, Usage: out.Usage,
					Millis: time.Since(begin).Milliseconds(), RunID: out.RunID,
				}
				if out.Report == nil {
					res.Error = "no report: " + out.Status
				}
				mu.Lock()
				if werr := appendResult(f, res); werr != nil {
					cancel(werr)
				} else if o.Progress != nil {
					o.Progress(res)
				}
				mu.Unlock()
			}
		})
	}
feed:
	for _, j := range jobs {
		select {
		case ch <- j:
		case <-ctx.Done():
			break feed
		}
	}
	close(ch)
	wg.Wait()
	return context.Cause(ctx)
}

func appendResult(f *os.File, r Result) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		return err
	}
	return f.Sync()
}

// Load reads a results file. A missing file is empty; a torn final line (a crash mid-write) is
// an error, because silently dropping results would bias the numbers.
func Load(path string) ([]Result, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Result
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 8<<20)
	for n := 1; sc.Scan(); n++ {
		var r Result
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return nil, fmt.Errorf("%s line %d: %w", path, n, err)
		}
		out = append(out, r)
	}
	return out, sc.Err()
}

// Summarise groups results into the rows the UI and README show.
func Summarise(rs []Result) []replay.EvalRow {
	type key struct{ sys, model, split string }
	rows := map[key]*replay.EvalRow{}
	for _, r := range rs {
		k := key{r.System, r.Model, "dev"}
		if r.HeldOut {
			k.split = "held_out"
		}
		e := rows[k]
		if e == nil {
			e = &replay.EvalRow{System: k.sys, Model: k.model, Split: k.split, ByIncident: map[string]int{}}
			rows[k] = e
		}
		e.Runs++
		e.Solved += b2i(r.Score.Solved)
		e.Service += b2i(r.Score.Service)
		e.Cause += b2i(r.Score.Cause)
		e.Evidence += b2i(r.Score.Evidence)
		e.Fix += b2i(r.Score.Fix)
		e.Errors += b2i(r.Error != "")
		e.AvgSteps += float64(r.Steps)
		e.AvgTokens += float64(r.Usage.InputTokens + r.Usage.OutputTokens)
		e.AvgMillis += float64(r.Millis)
		e.ByIncident[r.IncidentID] += b2i(r.Score.Solved)
	}
	out := make([]replay.EvalRow, 0, len(rows))
	for _, e := range rows {
		n := float64(e.Runs)
		e.AvgSteps, e.AvgTokens, e.AvgMillis = e.AvgSteps/n, e.AvgTokens/n, e.AvgMillis/n
		held := e.Split == "held_out"
		e.AvgCost = firstCost(rs, e.System, e.Model, &held)
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Split != b.Split {
			return a.Split < b.Split
		}
		if a.Model != b.Model {
			return a.Model < b.Model
		}
		return a.System < b.System
	})
	return out
}

// firstCost averages the estimated cost of first trials, as reported by the model adapter. The baseline
// is priced without the prompt cache: Claude Code pays extra to cache every prompt, which helps the
// agent's many calls and would only make a single call look dearer than it need be.
func firstCost(rs []Result, system, model string, heldOut *bool) float64 {
	sum, n := 0.0, 0
	for _, r := range rs {
		if r.System == system && r.Model == model && r.Trial == 1 && (heldOut == nil || r.HeldOut == *heldOut) {
			cost := r.Usage.EstimatedCostUSD
			if system == "baseline" {
				cost = mdl.PlainCost(model, r.Usage.InputTokens, r.Usage.OutputTokens)
			}
			sum += cost
			n++
		}
	}
	return sum / float64(max(n, 1))
}

// RegradeFixes marks the stored reports' fixes against the current answer key. Stored scores stay as
// they were; see results/README.md for the one change made to the key after the runs.
func RegradeFixes(rs []Result, cases []Case) {
	for i, r := range rs {
		for _, c := range cases {
			if c.Truth.ID == r.IncidentID && r.Report != nil {
				rs[i].Score.Fix = fixMatches(r.Report.Fix, c.Truth)
			}
		}
	}
}

// ScalePoints totals each system over every incident, for a system of the given size.
func ScalePoints(rs []Result, model string, services int) []replay.ScalePoint {
	var out []replay.ScalePoint
	for _, sys := range []string{"agent", "baseline"} {
		p := replay.ScalePoint{System: sys, Model: model, Services: services}
		for _, r := range rs {
			if r.System != sys || r.Model != model {
				continue
			}
			p.Runs++
			p.Solved += b2i(r.Score.Solved)
			p.Errors += b2i(r.Error != "")
			p.AvgTokens += float64(r.Usage.InputTokens + r.Usage.OutputTokens)
			p.AvgMillis += float64(r.Millis)
		}
		if p.Runs > 0 {
			p.AvgTokens /= float64(p.Runs)
			p.AvgMillis /= float64(p.Runs)
			p.AvgCost = firstCost(rs, sys, model, nil)
			out = append(out, p)
		}
	}
	return out
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
