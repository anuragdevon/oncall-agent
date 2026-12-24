package shop

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/incident"
)

const root = "../.."

// giveaways are words that would name an answer, or admit that the shop is staged.
var giveaways = regexp.MustCompile(`(?i)inject|simulat|chaos|scenario|staged|demo\b|\bfault|_fault|leak|storm|surge|contention|contended|` +
	`expired|misconfig|bad.deploy|bug|broken|root.cause|outage|saturat|exhaust|held.?out|missing.index`)

func TestIncidentSet(t *testing.T) {
	held := map[incident.Cause]bool{}
	seen := map[incident.Cause]bool{}
	for i, sc := range scenarios {
		if want := "inc-" + strconv.Itoa(101 + i)[1:]; sc.id != want {
			t.Errorf("incident %d is %q, want %q", i, sc.id, want)
		}
		if incident.Causes[sc.cause] == "" || seen[sc.cause] {
			t.Errorf("%s: cause %q is unknown or used twice", sc.id, sc.cause)
		}
		seen[sc.cause] = true
		if sc.heldOut {
			held[sc.cause] = true
		}
	}
	want := map[incident.Cause]bool{"connection_leak": true, "external_dependency": true, "expired_credential": true, "traffic_surge": true}
	if !reflect.DeepEqual(held, want) || len(seen) != 12 {
		t.Errorf("held out %v of %d causes", held, len(seen))
	}
}

func TestSnapshots(t *testing.T) {
	t.Parallel()
	for i := range scenarios {
		sc := &scenarios[i]
		t.Run(sc.id, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(root, "incidents", sc.id)
			s, err := incident.Load(dir) // also rejects duplicate IDs
			if err != nil {
				t.Fatal(err)
			}
			truth, err := incident.LoadTruth(filepath.Join(root, "truth", sc.id+".json"))
			if err != nil {
				t.Fatal(err)
			}
			checkOrder(t, s)
			checkTruth(t, sc, s, truth)
			checkAlert(t, sc, s)
			checkGiveaways(t, dir)
			if n := len(s.Logs); n < 500 || n > 3000 {
				t.Errorf("%d log lines, want 500 to 3000", n)
			}
			if n := liveChanges(s); n == 0 {
				t.Error("nothing was changed inside the window, so there is no red herring")
			}
		})
	}
}

func checkOrder(t *testing.T, s *incident.Snapshot) {
	last := s.Meta.Start
	for i, l := range s.Logs {
		if l.ID != "L"+strconv.Itoa(i+1) || l.Time.Before(last) || l.Time.After(s.Meta.End) {
			t.Fatalf("log line %d (%s at %s) is out of order or outside the window", i, l.ID, l.Time)
		}
		last = l.Time
	}
	for _, m := range s.Metrics {
		if m.ID != "M:"+m.Service+"."+m.Name || m.Unit == "" {
			t.Errorf("series %+v is mislabelled", m.ID)
		}
		if !slices.IsSortedFunc(m.Points, func(a, b incident.Point) int { return a.T.Compare(b.T) }) {
			t.Errorf("%s is out of order", m.ID)
		}
		if m.Service == cardnetName {
			t.Errorf("%s comes from inside a third party", m.ID)
		}
	}
	for i := 1; i < len(s.Deploys); i++ {
		if s.Deploys[i].Time.Before(s.Deploys[i-1].Time) {
			t.Error("deploys are out of order")
		}
	}
}

// checkTruth finds the evidence again from the snapshot, so a signal that went missing, or an ID
// that points at the wrong line, shows up as a difference.
func checkTruth(t *testing.T, sc *scenario, s *incident.Snapshot, truth *incident.Truth) {
	want, err := TruthFor(sc.id, s)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(truth, want) {
		t.Error("truth file does not match the snapshot; capture again")
	}
	ids := map[string]bool{}
	for _, l := range s.Logs {
		ids[l.ID] = true
	}
	for _, m := range s.Metrics {
		ids[m.ID] = true
	}
	for _, d := range s.Deploys {
		ids[d.ID] = true
	}
	for _, c := range s.Config.Changes {
		ids[c.ID] = true
	}
	for i, g := range truth.Evidence {
		for _, id := range g {
			if !ids[id] {
				t.Errorf("group %d cites %s, which does not exist", i+1, id)
			}
		}
	}
	if f := truth.Fix; f.Kind == incident.FixSetConfig {
		if cur, ok := s.Config.Current[f.Service][f.Key]; !ok || cur == f.Value {
			t.Errorf("fix sets %s.%s to %q, but it is %q (present: %v)", f.Service, f.Key, f.Value, cur, ok)
		}
	}
}

// checkAlert requires a quiet start and the alert metric over its limit when the alert fired.
func checkAlert(t *testing.T, sc *scenario, s *incident.Snapshot) {
	a := s.Meta.Alert
	if a.Service != sc.rule.service || a.FiredAt.Before(s.Meta.Start.Add(15*time.Second)) || a.FiredAt.After(s.Meta.End) {
		t.Errorf("alert on %s fired %s into the window", a.Service, a.FiredAt.Sub(s.Meta.Start))
	}
	for _, m := range s.Metrics {
		if m.ID != sc.rule.id() {
			continue
		}
		var after, over float64
		for _, p := range m.Points {
			switch {
			case p.T.Before(s.Meta.Start.Add(15*time.Second)) && p.V > sc.rule.limit:
				t.Errorf("%s was already %g at %s", m.ID, p.V, p.T)
			case p.T.After(a.FiredAt):
				after++
				if p.V > sc.rule.limit {
					over++
				}
			}
		}
		share := over / after
		switch sc.cause {
		case "no_fault":
			if last := m.Points[len(m.Points)-1].V; share > 0.25 || last > sc.rule.limit {
				t.Errorf("a false alarm stayed over its limit for %.0f%% of the rest", 100*share)
			}
		case "memory_leak": // comes in bursts, one for each exit
		default:
			if share < 0.8 {
				t.Errorf("over the limit for only %.0f%% of the time after the alert", 100*share)
			}
		}
	}
}

func checkGiveaways(t *testing.T, dir string) {
	files, err := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil || len(files) != 5 {
		t.Fatalf("files = %v, %v", files, err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(b)) {
			if w := giveaways.FindString(line); w != "" {
				t.Errorf("%s says %q: %.200s", filepath.Base(f), w, line)
				break
			}
		}
	}
}

func liveChanges(s *incident.Snapshot) (n int) {
	for _, d := range s.Deploys {
		if !d.Time.Before(s.Meta.Start) {
			n++
		}
	}
	for _, c := range s.Config.Changes {
		if !c.Time.Before(s.Meta.Start) {
			n++
		}
	}
	return n
}
