package evals

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/incident"
)

type stub struct {
	got   agentapi.Request
	reply string
	err   error
}

func (*stub) Name() string { return "stub" }
func (s *stub) Complete(_ context.Context, r agentapi.Request) (agentapi.Response, error) {
	s.got = r
	return agentapi.Response{JSON: json.RawMessage(s.reply)}, s.err
}

func TestBaselineSeesEveryMetricAndNeverTheTruth(t *testing.T) {
	snap, err := incident.Load("../incident/testdata/sample")
	if err != nil {
		t.Fatal(err)
	}
	m := &stub{reply: `{"service":"payments","cause":"config_error","evidence":[{"id":"C1","why":"x"}],"fix":{"kind":"none"}}`}
	out, err := Baseline{M: m}.Investigate(t.Context(), snap, 1)
	if err != nil || out.Report == nil {
		t.Fatalf("out %+v err %v", out, err)
	}
	for _, s := range snap.Metrics {
		if !out.Seen[s.ID] || !strings.Contains(m.got.Prompt, s.ID) {
			t.Errorf("baseline was not shown %s", s.ID)
		}
	}
	if !json.Valid(m.got.Schema) {
		t.Error("schema is not valid JSON")
	}
}

func TestBaselinePause(t *testing.T) {
	snap, err := incident.Load("../incident/testdata/sample")
	if err != nil {
		t.Fatal(err)
	}
	limit := errors.New("limit")
	b := Baseline{M: &stub{err: limit}, Paused: func(e error) bool { return errors.Is(e, limit) }}
	if _, err := b.Investigate(t.Context(), snap, 1); !errors.Is(err, ErrPaused) {
		t.Fatalf("got %v", err)
	}
}
