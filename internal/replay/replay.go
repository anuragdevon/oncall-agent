// Package replay is the file format the web UI plays back. One JSON file per investigation,
// plus index.json (Index). The UI needs nothing else and makes no model calls.
package replay

import (
	"time"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/incident"
)

type Kind string

const (
	KindStep     Kind = "step"     // Action, and Result unless it is the conclusion
	KindRejected Kind = "rejected" // the loop refused an action; Note says why
	KindCrash    Kind = "crash"    // the process died here
	KindResume   Kind = "resume"   // and picked up again; Note says from where
	KindApproval Kind = "approval" // Note: approved or denied
	KindFix      Kind = "fix"      // the fix ran on the live shop
	KindRecheck  Kind = "recheck"  // Note: recovered or not
)

type Event struct {
	Seq    int                  `json:"seq"`
	Kind   Kind                 `json:"kind"`
	At     time.Time            `json:"at"`
	Action *agentapi.Action     `json:"action,omitempty"`
	Result *agentapi.ToolResult `json:"result,omitempty"`
	Usage  *agentapi.Usage      `json:"usage,omitempty"`
	Millis int64                `json:"millis,omitempty"`
	Note   string               `json:"note,omitempty"`
}

type Score struct {
	Service  bool `json:"service"`
	Cause    bool `json:"cause"`
	Evidence bool `json:"evidence"` // every cited ID was seen, and each truth group is covered
	Fix      bool `json:"fix"`
	Solved   bool `json:"solved"` // Service && Cause && Evidence
}

type File struct {
	RunID   string             `json:"run_id"`
	Model   string             `json:"model"`
	Meta    incident.Meta      `json:"meta"`
	Truth   incident.Truth     `json:"truth"`
	Series  []incident.Series  `json:"series"`
	Cited   []incident.LogLine `json:"cited"` // log lines the report cites
	Deploys []incident.Deploy  `json:"deploys"`
	Config  incident.Config    `json:"config"`
	Events  []Event            `json:"events"`
	Report  *agentapi.Report   `json:"report,omitempty"`
	Score   Score              `json:"score"`
	Usage   agentapi.Usage     `json:"usage"`
}

type Index struct {
	Generated time.Time    `json:"generated"`
	Replays   []IndexEntry `json:"replays"`
	Evals     []EvalRow    `json:"evals"`
	Scale     []ScalePoint `json:"scale,omitempty"`
}

// ScalePoint is one system on one size of system, from the scale experiment.
type ScalePoint struct {
	System    string  `json:"system"`
	Model     string  `json:"model"`
	Services  int     `json:"services"`
	Runs      int     `json:"runs"`
	Solved    int     `json:"solved"`
	Errors    int     `json:"errors"`
	AvgTokens float64 `json:"avg_tokens"`
	AvgMillis float64 `json:"avg_millis"`
	AvgCost   float64 `json:"avg_cost"` // estimated US dollars, first trial only
}

type IndexEntry struct {
	File       string `json:"file"`
	IncidentID string `json:"incident_id"`
	AlertTitle string `json:"alert_title"`
	Name       string `json:"name"`
	Model      string `json:"model"`
	Solved     bool   `json:"solved"`
	HeldOut    bool   `json:"held_out"`
	Steps      int    `json:"steps"`
	Featured   string `json:"featured,omitempty"` // why it is worth watching, e.g. "crash and resume"
}

// EvalRow is one system (agent or baseline, on one model) over one split.
type EvalRow struct {
	System    string  `json:"system"` // "agent" or "baseline"
	Model     string  `json:"model"`
	Split     string  `json:"split"` // "dev" or "held_out"
	Runs      int     `json:"runs"`
	Solved    int     `json:"solved"`
	Service   int     `json:"service"`
	Cause     int     `json:"cause"`
	Evidence  int     `json:"evidence"`
	Fix       int     `json:"fix"`
	Errors    int     `json:"errors"` // runs that produced no report; counted as unsolved
	AvgSteps  float64 `json:"avg_steps"`
	AvgTokens float64 `json:"avg_tokens"`
	AvgMillis float64 `json:"avg_millis"`
	AvgCost   float64 `json:"avg_cost"` // estimated US dollars, first trial only
	// ByIncident: incident ID -> solved count.
	ByIncident map[string]int `json:"by_incident"`
}
