package incident

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const sample = "testdata/sample"

func TestLoadSample(t *testing.T) {
	s, err := Load(sample)
	if err != nil {
		t.Fatal(err)
	}
	if s.Meta.ID == "" || len(s.Logs) < 20 || len(s.Metrics) < 8 || len(s.Deploys) == 0 || len(s.Config.Changes) == 0 {
		t.Fatalf("sample looks incomplete: %d logs, %d series", len(s.Logs), len(s.Metrics))
	}
	for i := 1; i < len(s.Logs); i++ {
		if s.Logs[i].Time.Before(s.Logs[i-1].Time) {
			t.Errorf("%s is out of order", s.Logs[i].ID)
		}
	}
}

func TestRoundTrip(t *testing.T) {
	want, err := Load(sample)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "x")
	if err := Save(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Error("snapshot changed in a save and load")
	}
}

func TestDuplicateIDsRejected(t *testing.T) {
	s := &Snapshot{Logs: []LogLine{{ID: "L1"}, {ID: "L1"}}}
	if err := Save(t.TempDir(), s); err == nil || !strings.Contains(err.Error(), "L1") {
		t.Errorf("Save = %v, want a duplicate id error", err)
	}
}

func TestLoadBadLogLine(t *testing.T) {
	s, err := Load(sample)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := Save(dir, s); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "logs.jsonl"), []byte("{\"id\":\"L1\"}\nnope\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "after 1 lines") {
		t.Errorf("Load = %v, want an error saying where it stopped", err)
	}
}

func TestTruthRoundTrip(t *testing.T) {
	want := &Truth{ID: "inc-00", Service: "payments", Cause: "config_error", Evidence: [][]string{{"C2"}, {"L4", "L9"}}}
	path := filepath.Join(t.TempDir(), "truth", "inc-00.json")
	if err := SaveTruth(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadTruth(path)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, err)
	}
}
