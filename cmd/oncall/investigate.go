package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/agent"
	"github.com/anuragdevon/oncall-agent/internal/evals"
	"github.com/anuragdevon/oncall-agent/internal/incident"
	"github.com/anuragdevon/oncall-agent/internal/model"
	"github.com/anuragdevon/oncall-agent/internal/remedy"
	"github.com/anuragdevon/oncall-agent/internal/replay"
	"github.com/anuragdevon/oncall-agent/internal/shop"
)

// Each run keeps its own copy of the evidence, so it can resume after the shop is gone.
func snapshotDir(data, run string) string { return filepath.Join(data, "runs", run) }

func investigate(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("investigate", flag.ExitOnError)
	id := fs.String("incident", "", "recorded incident ID")
	live := fs.String("live", "", "control address of a running shop")
	root := fs.String("root", ".", "directory that holds incidents/")
	data := fs.String("data", "data", "directory for the journal")
	name := fs.String("model", model.Haiku, "model ID")
	run := fs.String("run", "", "run ID (default: from the incident and time)")
	fs.Parse(args)

	var snap *incident.Snapshot
	var err error
	if *live != "" {
		snap, err = shop.Dial(*live).Snapshot(ctx)
	} else {
		snap, err = loadIncident(*root, *id)
	}
	if err != nil {
		return err
	}
	if *run == "" {
		*run = snap.Meta.ID + "-" + time.Now().Format("0102-150405")
	}
	if err := checkID("run", *run); err != nil {
		return err
	}
	st, err := openStore(*data)
	if err != nil {
		return err
	}
	defer st.Close()
	// A second run with this ID would replace the evidence the first one resumes from.
	if err := os.MkdirAll(filepath.Join(*data, "runs"), 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(snapshotDir(*data, *run), 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("run %s already exists; continue it with: oncall resume -run %s", *run, *run)
		}
		return err
	}
	if err := incident.Save(snapshotDir(*data, *run), snap); err != nil {
		return err
	}
	fmt.Printf("run %s\nalert: %s: %s\n\n", *run, clean(snap.Meta.Alert.Title), clean(snap.Meta.Alert.Detail))
	d := evals.AgentDeps(st, newModel(*name), snap)
	d.Observe = printEvent
	res, err := agent.Run(ctx, d, agent.Options{RunID: *run, Incident: snap.Meta})
	return finish(res, err)
}

func resume(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("resume", flag.ExitOnError)
	data := fs.String("data", "data", "directory for the journal")
	name := fs.String("model", model.Haiku, "the model the run started with")
	run := fs.String("run", "", "run ID")
	fs.Parse(args)
	if err := checkID("run", *run); err != nil {
		return err
	}
	snap, err := incident.Load(snapshotDir(*data, *run))
	if err != nil {
		return err
	}
	st, err := openStore(*data)
	if err != nil {
		return err
	}
	defer st.Close()
	d := evals.AgentDeps(st, newModel(*name), snap)
	d.Observe = printEvent
	res, err := agent.Resume(ctx, d, *run)
	return finish(res, err)
}

func finish(res *agent.Result, err error) error {
	if err != nil {
		return err
	}
	if r := res.Report; r != nil {
		fmt.Printf("\ncause: %s in %s (confidence %.0f%%)\n%s\n", clean(string(r.Cause)), clean(r.Service), r.Confidence*100, clean(r.Summary))
		for _, c := range r.Evidence {
			fmt.Printf("  %-32s %s\n", clean(c.ID), clean(c.Why))
		}
		fmt.Printf("suggested fix: %s\n", describe(r.Fix))
		if r.Fix.Kind != incident.FixNone {
			fmt.Printf("to run it on a live shop: oncall approve -run %s -live ADDR\n", res.RunID)
		}
		return nil
	}
	if res.Resumable() {
		return fmt.Errorf("stopped (%s): %s\ncontinue with: oncall resume -run %s", res.Status, res.Reason, res.RunID)
	}
	return fmt.Errorf("no conclusion (%s): %s", res.Status, res.Reason)
}

func describe(f incident.Fix) string {
	switch f.Kind {
	case incident.FixNone:
		return "none: " + clean(f.Reason)
	case incident.FixSetConfig:
		return fmt.Sprintf("set %s on %s to %q", clean(f.Key), clean(f.Service), f.Value)
	default:
		return fmt.Sprintf("%s %s", f.Kind, clean(f.Service))
	}
}

func approve(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("approve", flag.ExitOnError)
	data := fs.String("data", "data", "directory for the journal")
	run := fs.String("run", "", "run ID")
	live := fs.String("live", "", "control address of the running shop")
	by := fs.String("by", "", "name to record as the approver (default: your user name)")
	fs.Parse(args)
	if err := checkID("run", *run); err != nil {
		return err
	}
	if *live == "" {
		return errors.New("give -live, the control address of the running shop")
	}
	snap, err := incident.Load(snapshotDir(*data, *run))
	if err != nil {
		return err
	}
	st, err := openStore(*data)
	if err != nil {
		return err
	}
	defer st.Close()
	res, err := agent.Load(ctx, st, *run)
	if err != nil {
		return err
	}
	if res.Report == nil {
		return errors.New("this run has no conclusion yet")
	}
	fix := res.Report.Fix
	if fix.Kind == incident.FixNone {
		return remedy.ErrNoFix
	}
	who := *by
	if u, err := user.Current(); who == "" && err == nil {
		who = u.Username
	}
	d := remedy.Deps{Store: st, Target: shopTarget{shop.Dial(*live)}, Snapshot: *snap, Observe: printEvent}

	// Approval always comes from a person at a prompt; there is no flag to skip it.
	plan, err := d.Target.Plan(ctx, fix)
	if err != nil {
		return err
	}
	change := ""
	if plan.To != "" {
		change = fmt.Sprintf(" (%s -> %s)", clean(plan.From), clean(plan.To))
	}
	fmt.Printf("%s\nfix: %s%s\nRun this on %s? Type yes to approve: ", clean(res.Report.Summary), describe(fix), change, *live)
	answer, err := readLine(ctx)
	if err != nil {
		return fmt.Errorf("no answer, nothing was run: %w", err)
	}
	if strings.TrimSpace(answer) != "yes" {
		return remedy.Deny(ctx, d, *run, fix, who)
	}
	if err := remedy.Approve(ctx, d, *run, fix, plan, who); err != nil && !errors.Is(err, remedy.ErrAlreadySent) {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	fmt.Println("Running the fix, then watching until the alert has stayed clear for 40 seconds...")
	out, err := remedy.Execute(ctx, d, *run)
	if err != nil {
		return err
	}
	fmt.Printf("%s: %s\n", out.Status, clean(out.Note))
	return nil
}

// readLine reads an answer from the terminal, and gives up when ctx ends so that Ctrl-C works.
func readLine(ctx context.Context) (string, error) {
	type line struct {
		s   string
		err error
	}
	ch := make(chan line, 1)
	go func() {
		s, err := bufio.NewReader(os.Stdin).ReadString('\n')
		ch <- line{s, err}
	}()
	select {
	case l := <-ch:
		return l.s, l.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// settle records what a person found out when nobody could tell whether a fix ran.
func settle(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("settle", flag.ExitOnError)
	data := fs.String("data", "data", "directory for the journal")
	run := fs.String("run", "", "run ID")
	ran := fs.String("ran", "", "did the fix run? yes or no")
	by := fs.String("by", "", "name to record (default: your user name)")
	fs.Parse(args)
	if err := checkID("run", *run); err != nil {
		return err
	}
	if *ran != "yes" && *ran != "no" {
		return errors.New("give -ran yes or -ran no")
	}
	st, err := openStore(*data)
	if err != nil {
		return err
	}
	defer st.Close()
	who := *by
	if u, err := user.Current(); who == "" && err == nil {
		who = u.Username
	}
	return remedy.Settle(ctx, remedy.Deps{Store: st, Observe: printEvent}, *run, *ran == "yes", who)
}

type shopTarget struct{ *shop.Client }

func (t shopTarget) Healthy(ctx context.Context) (bool, string, error) {
	ok, why := t.Client.Healthy(ctx)
	return ok, why, nil
}

func printEvent(e replay.Event) {
	switch {
	case e.Action != nil:
		mark := ""
		if e.Kind == replay.KindRejected {
			mark = " (refused: " + clean(e.Note) + ")"
		}
		fmt.Printf("%2d  %s\n    -> %s %s%s\n", e.Seq, clean(e.Action.Thought), clean(e.Action.Tool), clean(string(e.Action.Args)), mark)
	case e.Note != "":
		fmt.Printf("%2d  [%s] %s\n", e.Seq, e.Kind, clean(e.Note))
	}
}
