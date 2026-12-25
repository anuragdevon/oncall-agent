// Package incident defines the frozen evidence an investigation works from.
//
// On disk: incidents/<id>/{meta,metrics,deploys,config}.json and logs.jsonl.
// Ground truth lives apart, in truth/<id>.json, so no tool can ever read it.
package incident

import "time"

// Meta is everything the agent is told at the start.
type Meta struct {
	ID       string    `json:"id"` // opaque: "inc-01"; never hints at the cause
	Alert    Alert     `json:"alert"`
	Start    time.Time `json:"start"` // evidence window
	End      time.Time `json:"end"`
	Services []Service `json:"services"`
}

type Alert struct {
	Title   string    `json:"title"`
	Service string    `json:"service"` // where the symptom shows, often not the cause
	Detail  string    `json:"detail"`
	FiredAt time.Time `json:"fired_at"`
}

type Service struct {
	Name      string   `json:"name"`
	DependsOn []string `json:"depends_on"`
}

// LogLine IDs look like "L42", unique in a snapshot and ordered by time.
type LogLine struct {
	ID      string         `json:"id"`
	Time    time.Time      `json:"time"`
	Service string         `json:"service"`
	Level   string         `json:"level"` // debug, info, warn, error
	Msg     string         `json:"msg"`
	Fields  map[string]any `json:"fields,omitempty"`
}

// Series IDs look like "M:payments.latency_p99_ms".
type Series struct {
	ID      string  `json:"id"`
	Service string  `json:"service"`
	Name    string  `json:"name"`
	Unit    string  `json:"unit"`
	Points  []Point `json:"points"`
}

type Point struct {
	T time.Time `json:"t"`
	V float64   `json:"v"`
}

// Deploy IDs look like "D1".
type Deploy struct {
	ID      string    `json:"id"`
	Time    time.Time `json:"time"`
	Service string    `json:"service"`
	Version string    `json:"version"`
	Prev    string    `json:"prev"`
	Summary string    `json:"summary"`
	Diff    string    `json:"diff,omitempty"`
}

// ConfigChange IDs look like "C1".
type ConfigChange struct {
	ID      string    `json:"id"`
	Time    time.Time `json:"time"`
	Service string    `json:"service"`
	Key     string    `json:"key"`
	Old     string    `json:"old"`
	New     string    `json:"new"`
	Author  string    `json:"author"`
}

type Config struct {
	Current map[string]map[string]string `json:"current"` // service -> key -> value
	Changes []ConfigChange               `json:"changes"`
}

type Snapshot struct {
	Meta    Meta
	Logs    []LogLine
	Metrics []Series
	Deploys []Deploy
	Config  Config
}

// Truth is what the evals score against.
type Truth struct {
	ID      string `json:"id"`
	Name    string `json:"name"` // human title, shown only after an investigation
	Service string `json:"service"`
	Cause   Cause  `json:"cause"`
	// Evidence holds groups of IDs. A report must cite at least one ID from every group.
	Evidence [][]string `json:"evidence"`
	Fix      Fix        `json:"fix"`
	// AlsoFixes are other fixes shown to work on the live shop.
	AlsoFixes []Fix  `json:"also_fixes,omitempty"`
	HeldOut   bool   `json:"held_out"`
	Story     string `json:"story"` // two or three plain sentences on what really happened
}

type FixKind string

const (
	FixRollback  FixKind = "rollback"
	FixRestart   FixKind = "restart"
	FixSetConfig FixKind = "set_config"
	FixNone      FixKind = "none" // nothing to do, or outside our control
)

type Fix struct {
	Kind    FixKind `json:"kind"`
	Service string  `json:"service,omitempty"`
	Key     string  `json:"key,omitempty"`
	Value   string  `json:"value,omitempty"`
	Reason  string  `json:"reason,omitempty"`
}

// Plan is what running a fix would do on one live system right now. An approval covers a plan, not
// just a fix: "roll back" means something else after the next release, or on another system.
type Plan struct {
	Target string `json:"target"` // the live system's own ID, which survives its restarts
	From   string `json:"from,omitempty"`
	To     string `json:"to,omitempty"`
}
