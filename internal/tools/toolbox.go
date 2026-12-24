// Package tools gives an investigator read-only access to a snapshot's evidence.
//
// Results are written for a model with a limited context: every one is capped, shows times one
// way, and lists in Refs exactly the evidence it displays. Recorded text is untrusted, so it only
// ever appears quoted or behind a line prefix.
package tools

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/incident"
	"github.com/anuragdevon/oncall-agent/internal/logql"
)

type tool struct {
	spec agentapi.ToolSpec
	args []string // names, for error messages
	run  func(json.RawMessage) agentapi.ToolResult
}

type toolbox struct {
	snap     *incident.Snapshot
	window   logql.Window
	services []string
	series   []incident.Series // finite points in time order
	tools    []tool
}

// New indexes the snapshot. The caller must not modify it afterwards; the toolbox never does, so
// it is safe for concurrent use.
func New(snap *incident.Snapshot) agentapi.Toolbox {
	if snap == nil {
		snap = &incident.Snapshot{}
	}
	b := &toolbox{snap: snap, window: logql.Window{Start: snap.Meta.Start, End: snap.Meta.End}}
	b.services = serviceNames(snap)
	for _, s := range snap.Metrics {
		s.Points = slices.DeleteFunc(slices.Clone(s.Points), func(p incident.Point) bool {
			return math.IsNaN(p.V) || math.IsInf(p.V, 0)
		})
		slices.SortStableFunc(s.Points, func(x, y incident.Point) int { return x.T.Compare(y.T) })
		b.series = append(b.series, s)
	}
	slices.SortStableFunc(b.series, func(x, y incident.Series) int { return cmp.Compare(x.ID, y.ID) })
	b.tools = []tool{
		b.summarizeLogsTool(), b.searchLogsTool(),
		b.listMetricsTool(), b.getMetricsTool(),
		b.listDeploysTool(), b.getConfigTool(),
	}
	return b
}

func serviceNames(snap *incident.Snapshot) []string {
	set := map[string]bool{}
	for _, s := range snap.Meta.Services {
		set[s.Name] = true
	}
	for i := range snap.Logs {
		set[snap.Logs[i].Service] = true
	}
	for _, s := range snap.Metrics {
		set[s.Service] = true
	}
	for _, d := range snap.Deploys {
		set[d.Service] = true
	}
	for _, c := range snap.Config.Changes {
		set[c.Service] = true
	}
	for name := range snap.Config.Current {
		set[name] = true
	}
	// Load rejects bad names; this covers snapshots built any other way.
	maps.DeleteFunc(set, func(name string, _ bool) bool { return !incident.ValidService(name) })
	return slices.Sorted(maps.Keys(set))
}

func (b *toolbox) Specs() []agentapi.ToolSpec {
	specs := make([]agentapi.ToolSpec, len(b.tools))
	for i, t := range b.tools {
		specs[i] = t.spec
		specs[i].Schema = bytes.Clone(t.spec.Schema)
	}
	return specs
}

func (b *toolbox) Call(ctx context.Context, name string, args json.RawMessage) agentapi.ToolResult {
	if err := ctx.Err(); err != nil {
		return failf("the call was cancelled: %v", err)
	}
	names := make([]string, len(b.tools))
	for i, t := range b.tools {
		if t.spec.Name == name {
			return t.run(args)
		}
		names[i] = t.spec.Name
	}
	return failf("there is no tool named %s. Available tools: %s", Quoted(name, 60), strings.Join(names, ", "))
}

// params are the properties of a tool's argument schema.
type params map[string]map[string]any

func newTool[T any](name, description string, props params, required []string, run func(T) agentapi.ToolResult) tool {
	schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		schema["required"] = required
	}
	raw, err := json.Marshal(schema)
	if err != nil {
		panic(err) // the schemas are literals plus strings
	}
	t := tool{
		spec: agentapi.ToolSpec{Name: name, Description: description, Schema: raw},
		args: slices.Sorted(maps.Keys(props)),
	}
	t.run = func(raw json.RawMessage) agentapi.ToolResult {
		var args T
		if err := decode(raw, &args); err != nil {
			return failf("bad arguments for %s: %v. It accepts: %s", name, err, strings.Join(t.args, ", "))
		}
		return run(args)
	}
	return t
}

func decode(raw json.RawMessage, into any) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if raw[0] != '{' {
		return errors.New(`arguments must be a JSON object, such as {}`)
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		var te *json.UnmarshalTypeError
		if errors.As(err, &te) {
			return fmt.Errorf("%q has the wrong type (got a JSON %s)", te.Field, te.Value)
		}
		return errors.New(clip(strings.TrimPrefix(err.Error(), "json: "), 200))
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("there is extra text after the JSON object")
	}
	return nil
}

func (b *toolbox) serviceParam() map[string]any {
	p := map[string]any{"type": "string", "description": "Only this service."}
	if len(b.services) > 0 {
		p["enum"] = b.services
	}
	return p
}

func timeParam(which string) map[string]any {
	return map[string]any{"type": "string", "description": which + ` time, inclusive, UTC: "14:03:05" or "12-24 14:03:05".`}
}

func (b *toolbox) checkService(name string) error {
	if name == "" || slices.Contains(b.services, name) {
		return nil
	}
	return fmt.Errorf("there is no service %s. Services: %s", Quoted(name, 60), strings.Join(b.services, ", "))
}

// span is an optional, inclusive time range.
type span struct{ since, until time.Time }

func (b *toolbox) span(since, until string) (s span, err error) {
	if since != "" {
		if s.since, err = b.window.ParseTime(since); err != nil {
			return s, fmt.Errorf("since: %w", err)
		}
	}
	if until != "" {
		if s.until, err = b.window.ParseTime(until); err != nil {
			return s, fmt.Errorf("until: %w", err)
		}
	}
	if since != "" && until != "" && s.until.Before(s.since) {
		return s, fmt.Errorf("until (%s) is before since (%s)", FormatTime(s.until), FormatTime(s.since))
	}
	return s, nil
}

func (s span) contains(t time.Time) bool {
	return (s.since.IsZero() || logql.CompareTime(t, s.since) >= 0) &&
		(s.until.IsZero() || logql.CompareTime(t, s.until) <= 0)
}

func (b *toolbox) windowText() string {
	return fmt.Sprintf("Evidence window %s to %s UTC; alert at %s.",
		FormatTime(b.window.Start), FormatTime(b.window.End), FormatTime(b.snap.Meta.Alert.FiredAt))
}
