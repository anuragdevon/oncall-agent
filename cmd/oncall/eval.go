package main

import (
	"cmp"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/agent"
	"github.com/anuragdevon/oncall-agent/internal/evals"
	"github.com/anuragdevon/oncall-agent/internal/incident"
	"github.com/anuragdevon/oncall-agent/internal/model"
	"github.com/anuragdevon/oncall-agent/internal/replay"
)

func loadCases(root, split string) ([]evals.Case, error) {
	paths, err := filepath.Glob(filepath.Join(root, "truth", "*.json"))
	if err != nil {
		return nil, err
	}
	var out []evals.Case
	for _, p := range paths {
		t, err := incident.LoadTruth(p)
		if err != nil {
			return nil, err
		}
		if split == "dev" && t.HeldOut || split == "held_out" && !t.HeldOut {
			continue
		}
		snap, err := loadIncident(root, t.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, evals.Case{Snap: snap, Truth: *t})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no incidents under %s for split %q", root, split)
	}
	return out, nil
}

func eval(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("eval", flag.ExitOnError)
	root := fs.String("root", ".", "directory that holds incidents/ and truth/")
	data := fs.String("data", "data", "directory for the journal")
	out := fs.String("out", "results/dev.jsonl", "results file; finished trials are skipped")
	split := fs.String("split", "dev", "dev, held_out or all; keep held_out for the final run")
	names := fs.String("models", model.Haiku, "comma-separated model IDs")
	systems := fs.String("systems", "agent,baseline", "which systems to run")
	trials := fs.Int("trials", 3, "runs per incident")
	parallel := fs.Int("parallel", 4, "runs at once")
	label := fs.String("label", "eval", "round name; change it when the prompt or tools change")
	fs.Parse(args)
	if !slices.Contains([]string{"dev", "held_out", "all"}, *split) {
		return fmt.Errorf("unknown split %q", *split)
	}
	cases, err := loadCases(*root, *split)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		return err
	}
	st, err := openStore(*data)
	if err != nil {
		return err
	}
	defer st.Close()
	var run []evals.System
	for _, name := range strings.Split(*names, ",") {
		m := newModel(name)
		if strings.Contains(*systems, "agent") {
			run = append(run, evals.Agent{Store: st, M: m, Label: *label})
		}
		if strings.Contains(*systems, "baseline") {
			run = append(run, evals.Baseline{M: m, Paused: func(err error) bool {
				// Only a bad reply is the model's fault; anything else must not count against it.
				return model.KindOf(err) != model.BadReply
			}})
		}
	}
	return evals.Run(ctx, run, cases, evals.Options{Trials: *trials, Parallel: *parallel, Path: *out,
		Progress: func(r evals.Result) {
			got := "no report"
			if r.Report != nil {
				got = string(r.Report.Cause) + " in " + r.Report.Service
			}
			fmt.Printf("%s %-8s %-18s %s #%d solved=%-5t evidence=%-5t fix=%-5t steps=%d %5.1fs %s %s\n",
				time.Now().Format("15:04:05"), r.System, r.Model, r.IncidentID, r.Trial, r.Score.Solved,
				r.Score.Evidence, r.Score.Fix, r.Steps, float64(r.Millis)/1000, clean(got), clean(r.Error))
		}})
}

func readResults(list string) ([]evals.Result, error) {
	var all []evals.Result
	for _, p := range strings.Split(list, ",") {
		rs, err := evals.Load(p)
		if err != nil {
			return nil, err
		}
		all = append(all, rs...)
	}
	return all, nil
}

func report(_ context.Context, args []string) error {
	fs := flag.NewFlagSet("report", flag.ExitOnError)
	in := fs.String("in", "results/final.jsonl", "comma-separated results files")
	fs.Parse(args)
	rs, err := readResults(*in)
	if err != nil {
		return err
	}
	fmt.Println("| Split | Model | System | Solved | 95% interval | Service | Cause | Evidence | Fix | Steps | Tokens | Seconds |")
	fmt.Println("|---|---|---|---|---|---|---|---|---|---|---|---|")
	for _, r := range evals.Summarise(rs) {
		lo, hi := evals.Wilson(r.Solved, r.Runs)
		fmt.Printf("| %s | %s | %s | **%d of %d** | %.0f–%.0f%% | %d | %d | %d | %d | %.1f | %.0f | %.0f |\n",
			strings.ReplaceAll(r.Split, "_", " "), r.Model, r.System, r.Solved, r.Runs, lo*100, hi*100,
			r.Service, r.Cause, r.Evidence, r.Fix, r.AvgSteps, r.AvgTokens, r.AvgMillis/1000)
	}
	return nil
}

func export(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("export", flag.ExitOnError)
	root := fs.String("root", ".", "directory that holds incidents/ and truth/")
	data := fs.String("data", "data", "directory for the journal")
	in := fs.String("in", "results/final.jsonl", "comma-separated results files")
	out := fs.String("out", "web/data", "output directory")
	trial := fs.Int("trial", 1, "which trial to record for each incident; fixed, so good runs aren't cherry-picked")
	fs.Parse(args)
	rs, err := readResults(*in)
	if err != nil {
		return err
	}
	if len(rs) == 0 {
		return fmt.Errorf("no results in %s", *in)
	}
	cases, err := loadCases(*root, "all")
	if err != nil {
		return err
	}
	byID := map[string]evals.Case{}
	for _, c := range cases {
		byID[c.Truth.ID] = c
	}
	st, err := openStore(*data)
	if err != nil {
		return err
	}
	defer st.Close()
	idx := replay.Index{Generated: time.Now().UTC().Truncate(time.Second), Evals: evals.Summarise(rs)}
	for _, r := range rs {
		c, ok := byID[r.IncidentID]
		if r.System != "agent" || r.Trial != *trial || !ok || r.RunID == "" {
			continue
		}
		events, err := agent.Events(ctx, st, r.RunID)
		if err != nil {
			return fmt.Errorf("%s: %w", r.RunID, err)
		}
		f := buildReplay(r.RunID, r.Model, c, events, r)
		name := fmt.Sprintf("%s-%s.json", r.IncidentID, r.Model)
		if err := writeJSON(filepath.Join(*out, name), f); err != nil {
			return err
		}
		idx.Replays = append(idx.Replays, replay.IndexEntry{File: name, IncidentID: r.IncidentID,
			AlertTitle: c.Snap.Meta.Alert.Title, Name: c.Truth.Name, Model: r.Model,
			Solved: r.Score.Solved, HeldOut: r.HeldOut, Steps: r.Steps})
	}
	slices.SortFunc(idx.Replays, func(a, b replay.IndexEntry) int {
		return cmp.Or(cmp.Compare(a.IncidentID, b.IncidentID), cmp.Compare(a.Model, b.Model))
	})
	if err := writeJSON(filepath.Join(*out, "index.json"), idx); err != nil {
		return err
	}
	fmt.Printf("wrote %d recordings and %d result rows to %s\n", len(idx.Replays), len(idx.Evals), *out)
	return writeJSON(filepath.Join(*out, "source.json"), map[string]bool{"sample": false})
}

func buildReplay(run, name string, c evals.Case, events []replay.Event, r evals.Result) replay.File {
	f := replay.File{RunID: run, Model: name, Meta: c.Snap.Meta, Truth: c.Truth, Series: c.Snap.Metrics,
		Deploys: c.Snap.Deploys, Config: c.Snap.Config, Events: events, Report: r.Report, Score: r.Score, Usage: r.Usage}
	if r.Report != nil {
		cited := map[string]bool{}
		for _, e := range r.Report.Evidence {
			cited[e.ID] = true
		}
		for _, l := range c.Snap.Logs {
			if cited[l.ID] {
				f.Cited = append(f.Cited, l)
			}
		}
	}
	return f
}

func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}
