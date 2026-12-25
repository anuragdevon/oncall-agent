package shop

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/incident"
)

// view selects evidence IDs from a snapshot.
type view struct{ *incident.Snapshot }

func (v view) logs(service, msg string, match func(map[string]any) bool) []string {
	var ids []string
	for _, l := range v.Logs {
		if l.Service == service && l.Msg == msg && (match == nil || match(l.Fields)) {
			ids = append(ids, l.ID)
		}
	}
	return ids
}

func (v view) lastLog(service, msg string) []string {
	ids := v.logs(service, msg, nil)
	return ids[max(0, len(ids)-1):]
}

func (v view) deploys(service, version string) []string {
	for _, d := range v.Deploys {
		if d.Service == service && d.Version == version {
			return []string{d.ID}
		}
	}
	return nil
}

func (v view) changes(service, key string) []string {
	var ids []string
	for _, c := range v.Config.Changes {
		if c.Service == service && c.Key == key && c.Author != fixAuthor {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

func status(code float64) func(map[string]any) bool {
	return func(f map[string]any) bool { return f["status"] == code }
}

func timedOut(f map[string]any) bool { return f["err"] == context.DeadlineExceeded.Error() }

// Incidents lists the incident IDs.
func Incidents() []string {
	var ids []string
	for _, sc := range scenarios {
		ids = append(ids, sc.id)
	}
	return ids
}

// Capture waits for the whole evidence window to pass, then returns it.
func (s *Stack) Capture(ctx context.Context) (*incident.Snapshot, error) {
	select {
	case <-s.broke:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.ctx.Done():
		return nil, errors.New("shop: stopped")
	}
	select {
	case <-time.After(time.Until(s.brokeAt.Add(s.opt.Broken))):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return s.Snapshot()
}

// Snapshot freezes what has been recorded so far. It fails until the alert has fired.
func (s *Stack) Snapshot() (*incident.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.alert == nil {
		peak := 0.0
		if m := s.series[s.sc.rule.id()]; m != nil {
			for _, p := range m.Points {
				peak = max(peak, p.V)
			}
		}
		return nil, fmt.Errorf("shop: the alert has not fired: %s on %s peaked at %g, limit %g",
			s.sc.rule.metric, s.sc.rule.service, peak, s.sc.rule.limit)
	}
	end := now()
	start := s.windowFrom.UTC().Truncate(time.Millisecond)
	if oldest := end.Add(-10 * time.Minute); start.Before(oldest) {
		start = oldest
	}
	inside := func(t time.Time) bool { return !t.Before(start) && !t.After(end) }
	snap := &incident.Snapshot{
		Meta:    incident.Meta{ID: s.sc.id, Alert: *s.alert, Start: start, End: end, Services: topology},
		Deploys: slices.Clone(s.st.Deploys),
		Config:  incident.Config{Current: settings{}, Changes: slices.Clone(s.st.Changes)},
	}
	for _, l := range s.logs {
		if inside(l.Time) {
			l.Time = l.Time.Truncate(time.Millisecond)
			snap.Logs = append(snap.Logs, l)
		}
	}
	slices.SortStableFunc(snap.Logs, func(a, b incident.LogLine) int { return a.Time.Compare(b.Time) })
	for i := range snap.Logs {
		snap.Logs[i].ID = "L" + strconv.Itoa(i+1)
	}
	for _, id := range slices.Sorted(maps.Keys(s.series)) {
		m := *s.series[id]
		m.Points = slices.DeleteFunc(slices.Clone(m.Points), func(p incident.Point) bool { return !inside(p.T) })
		if len(m.Points) > 0 {
			snap.Metrics = append(snap.Metrics, m)
		}
	}
	slices.SortStableFunc(snap.Deploys, func(a, b incident.Deploy) int { return a.Time.Compare(b.Time) })
	for i := range snap.Deploys {
		snap.Deploys[i].ID = "D" + strconv.Itoa(i+1)
	}
	slices.SortStableFunc(snap.Config.Changes, func(a, b incident.ConfigChange) int { return a.Time.Compare(b.Time) })
	for i := range snap.Config.Changes {
		snap.Config.Changes[i].ID = "C" + strconv.Itoa(i+1)
	}
	for svc, kv := range s.st.Config {
		snap.Config.Current[svc] = maps.Clone(kv)
	}
	return snap, nil
}

// TruthFor returns the ground truth of an incident with the evidence IDs of this snapshot of it, for
// runs on a live shop. It fails if the snapshot was taken before all the evidence had appeared.
// Only evals and replay export may call it: nothing an agent can reach, Client included, offers it.
func TruthFor(id string, snap *incident.Snapshot) (*incident.Truth, error) {
	sc := scenarioByID(id)
	if sc == nil {
		return nil, fmt.Errorf("shop: unknown incident %q", id)
	}
	if snap == nil || snap.Meta.ID != id {
		return nil, fmt.Errorf("shop: the snapshot is not of %s", id)
	}
	return sc.truthFor(snap)
}

// truthFor names the evidence in a snapshot of the scenario. It fails if any of it is missing.
func (sc *scenario) truthFor(snap *incident.Snapshot) (*incident.Truth, error) {
	t := &incident.Truth{
		ID: sc.id, Name: sc.name, Service: sc.service, Cause: sc.cause, Fix: sc.fix, AlsoFixes: sc.also,
		HeldOut: sc.heldOut, Story: sc.story, Evidence: sc.evidence(view{snap}),
	}
	present := map[string]bool{}
	for _, m := range snap.Metrics {
		present[m.ID] = true
	}
	for i, g := range t.Evidence {
		// Only metrics can be absent here: every other ID was read from the snapshot.
		g = slices.DeleteFunc(g, func(id string) bool { return strings.HasPrefix(id, "M:") && !present[id] })
		if len(g) == 0 {
			return nil, fmt.Errorf("%s: evidence group %d has no match in the snapshot", sc.id, i+1)
		}
		t.Evidence[i] = g
	}
	return t, nil
}

// CaptureAll records the given incidents (all of them if ids is empty) at the same time, into
// <root>/incidents/<id> and <root>/truth/<id>.json. Nothing is written for an incident that failed.
func CaptureAll(ctx context.Context, root string, ids []string, opt StartOptions, logf func(string, ...any)) error {
	if len(ids) == 0 {
		ids = Incidents()
	}
	errs := make([]error, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Go(func() {
			opt := opt
			opt.Incident = id
			for try := 1; try <= 2; try++ {
				if errs[i] = captureOne(ctx, root, opt, logf); errs[i] == nil || ctx.Err() != nil {
					return
				}
				logf("%s: attempt %d: %v", id, try, errs[i])
			}
		})
		time.Sleep(150 * time.Millisecond) // spread the start-up work
	}
	wg.Wait()
	return errors.Join(errs...)
}

func captureOne(ctx context.Context, root string, opt StartOptions, logf func(string, ...any)) error {
	st, err := Start(ctx, opt)
	if err != nil {
		return err
	}
	defer st.Close()
	snap, err := st.Capture(ctx)
	if err != nil {
		return err
	}
	if fired, broke := snap.Meta.Alert.FiredAt, st.brokeAt; st.sc.cause != "memory_leak" && fired.Before(broke) {
		return fmt.Errorf("%s: alert fired %s early", opt.Incident, broke.Sub(fired).Round(time.Millisecond))
	}
	truth, err := TruthFor(opt.Incident, snap)
	if err != nil {
		return err
	}
	if err := incident.Save(filepath.Join(root, "incidents", opt.Incident), snap); err != nil {
		return err
	}
	if err := incident.SaveTruth(filepath.Join(root, "truth", opt.Incident+".json"), truth); err != nil {
		return err
	}
	logf("%s: %d log lines, %d series, alert %s after the window opened: %s", opt.Incident, len(snap.Logs), len(snap.Metrics),
		snap.Meta.Alert.FiredAt.Sub(snap.Meta.Start).Round(time.Second), snap.Meta.Alert.Detail)
	return nil
}
