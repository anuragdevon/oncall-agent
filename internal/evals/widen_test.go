package evals

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/anuragdevon/oncall-agent/internal/incident"
	"github.com/anuragdevon/oncall-agent/internal/tools"
)

func TestWidenKeepsTheIncidentIntact(t *testing.T) {
	paths, _ := filepath.Glob("../../truth/*.json")
	if len(paths) != 12 {
		t.Fatalf("found %d truths", len(paths))
	}
	for _, p := range paths {
		tr, err := incident.LoadTruth(p)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(tr.ID, func(t *testing.T) {
			t.Parallel()
			in, err := incident.Load("../../incidents/" + tr.ID)
			if err != nil {
				t.Fatal(err)
			}
			wide, wt, err := Widen(in, *tr, 45)
			if err != nil {
				t.Fatal(err)
			}
			if err := incident.Save(t.TempDir(), wide); err != nil {
				t.Fatal("widened snapshot is invalid:", err)
			}
			again, _, _ := Widen(in, *tr, 45)
			if !reflect.DeepEqual(wide, again) {
				t.Error("not repeatable")
			}
			before, after := logText(in, tr.Evidence), logText(wide, wt.Evidence)
			if !reflect.DeepEqual(before, after) {
				t.Error("the truth no longer points at the same evidence")
			}
			if in.Logs[0].ID != "L1" || len(in.Meta.Services) > 8 {
				t.Error("the original was changed")
			}
			box := tools.New(wide)
			for _, c := range overview(wide) {
				if r := box.Call(t.Context(), c.tool, c.args); r.IsError {
					t.Fatalf("%s: %s", c.tool, r.Text)
				} else if c.tool != "list_metrics" && strings.Contains(r.Text, "narrow by") {
					t.Errorf("%s %s was cut short for the baseline", c.tool, c.args)
				}
			}
		})
	}
}

func logText(s *incident.Snapshot, groups [][]string) [][]string {
	text := map[string]string{}
	for _, l := range s.Logs {
		text[l.ID] = l.Time.String() + l.Service + l.Msg
	}
	for _, d := range s.Deploys {
		text[d.ID] = d.Time.String() + d.Service + d.Version
	}
	for _, c := range s.Config.Changes {
		text[c.ID] = c.Time.String() + c.Service + c.Key
	}
	for _, m := range s.Metrics {
		text[m.ID] = m.ID
	}
	out := make([][]string, len(groups))
	for i, g := range groups {
		for _, id := range g {
			out[i] = append(out[i], text[id])
		}
	}
	return out
}
