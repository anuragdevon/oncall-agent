package mcpserver

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anuragdevon/oncall-agent/internal/incident"
	"github.com/anuragdevon/oncall-agent/internal/tools"
)

func snapshot() *incident.Snapshot {
	now := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	return &incident.Snapshot{
		Meta: incident.Meta{Start: now, End: now.Add(time.Minute), Alert: incident.Alert{Title: "Checkout slow", Service: "shop", FiredAt: now}},
		Logs: []incident.LogLine{{ID: "L1", Time: now, Service: "shop", Level: "error", Msg: "boom"}},
	}
}

func connect(t *testing.T, snap *incident.Snapshot) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	serverSide, clientSide := mcp.NewInMemoryTransports()
	if _, err := newServer(snap).Connect(ctx, serverSide, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, clientSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func TestListTools(t *testing.T) {
	t.Parallel()
	session := connect(t, snapshot())
	got, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]json.RawMessage{}
	for _, s := range tools.New(snapshot()).Specs() {
		want[s.Name] = s.Schema
	}
	if len(got.Tools) != len(want) {
		t.Fatalf("%d tools, want %d", len(got.Tools), len(want))
	}
	for _, tool := range got.Tools {
		var schema any
		if err := json.Unmarshal(want[tool.Name], &schema); err != nil || !reflect.DeepEqual(tool.InputSchema, schema) {
			t.Errorf("%s: schema %v, want %v (%v)", tool.Name, tool.InputSchema, schema, err)
		}
		if a := tool.Annotations; a == nil || !a.ReadOnlyHint || a.OpenWorldHint == nil || *a.OpenWorldHint {
			t.Errorf("%s: annotations %+v", tool.Name, a)
		}
	}
	if in := session.InitializeResult().Instructions; !strings.Contains(in, "Checkout slow") || !strings.Contains(in, "summarize_logs") {
		t.Errorf("instructions: %s", in)
	}
}

func TestCallTool(t *testing.T) {
	t.Parallel()
	session := connect(t, snapshot())
	for _, tc := range []struct {
		name    string
		args    any
		want    string
		isError bool
	}{
		{"search_logs", map[string]any{"query": "level = error"}, `L1 12-24 14:00:00 error shop "boom"`, false},
		{"get_config", nil, "0 config changes", false},
		{"search_logs", map[string]any{"query": "level ="}, "Valid example", true},
	} {
		r, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.name, Arguments: tc.args})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if text := r.Content[0].(*mcp.TextContent).Text; r.IsError != tc.isError || !strings.Contains(text, tc.want) {
			t.Errorf("%s %v = (error %v) %s", tc.name, tc.args, r.IsError, text)
		}
	}
	if _, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "nope"}); err == nil {
		t.Error("an unknown tool succeeded")
	}
}

func TestNilSnapshot(t *testing.T) {
	t.Parallel()
	if _, err := connect(t, nil).ListTools(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
}
