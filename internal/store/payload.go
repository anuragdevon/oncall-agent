package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/incident"
)

// Payload is what one journal event says. The set is closed: every kind is in decoders.
type Payload interface{ kind() string }

// Budget bounds one investigation. It is journaled so a resumed run keeps its limits.
type Budget struct {
	MaxSteps  int           `json:"max_steps"`
	MaxTokens int           `json:"max_tokens"`
	MaxWall   time.Duration `json:"max_wall"` // working time; pauses and downtime don't count
}

// Started opens every run. It freezes the system prompt and tools, so a resumed run asks the
// model exactly what the original process would have.
type Started struct {
	Model    string              `json:"model"`
	Incident incident.Meta       `json:"incident"`
	System   string              `json:"system"`
	Tools    []agentapi.ToolSpec `json:"tools"`
	Budget   Budget              `json:"budget"`
}

// Resumed marks a new process picking the run up. Crashed means the last one died mid-work.
type Resumed struct {
	Crashed bool   `json:"crashed"`
	Note    string `json:"note"`
}

// Paused stops a run that can be resumed later.
type Paused struct {
	Status      string    `json:"status"`
	Reason      string    `json:"reason"`
	ResumeAfter time.Time `json:"resume_after,omitzero"`
}

// Ended stops a run for good, without a report.
type Ended struct {
	Status string `json:"status"`
	Reason string `json:"reason"`
}

type ModelIntent struct {
	Turn int `json:"turn"`
}

// ModelResult is a reply as received, before any validation.
type ModelResult struct {
	Reply   string         `json:"reply"`
	Problem string         `json:"problem,omitempty"` // set when the adapter found no usable reply
	Usage   agentapi.Usage `json:"usage"`
	Millis  int64          `json:"millis"`
}

type ModelFailed struct {
	Kind   string         `json:"kind"`
	Error  string         `json:"error"`
	Usage  agentapi.Usage `json:"usage"`
	Millis int64          `json:"millis"`
}

// Rejected records a reply the loop refused. Action is nil when it couldn't be parsed.
type Rejected struct {
	Action *agentapi.Action `json:"action,omitempty"`
	Reason string           `json:"reason"`
}

type ToolIntent struct {
	Step   int             `json:"step"`
	Action agentapi.Action `json:"action"`
}

type ToolResult struct {
	Step   int                 `json:"step"`
	Result agentapi.ToolResult `json:"result"`
	Millis int64               `json:"millis"`
}

type Concluded struct {
	Step   int             `json:"step"`
	Action agentapi.Action `json:"action"`
	Report agentapi.Report `json:"report"`
}

// Approval is one person's decision on one exact fix.
type Approval struct {
	Fix      incident.Fix  `json:"fix"`
	Key      string        `json:"key"`
	Approved bool          `json:"approved"`
	By       string        `json:"by"`
	Plan     incident.Plan `json:"plan,omitzero"`
}

type FixIntent struct {
	Key  string        `json:"key"`
	Fix  incident.Fix  `json:"fix"`
	Plan incident.Plan `json:"plan,omitzero"`
	// AlreadyClear: the alert had cleared before the fix was sent, so recovery proves nothing about it.
	AlreadyClear bool `json:"already_clear,omitempty"`
}

type FixResult struct {
	Key     string       `json:"key"`
	Fix     incident.Fix `json:"fix"`
	Applied bool         `json:"applied"`
	Note    string       `json:"note"`
	Millis  int64        `json:"millis"`
}

// NeedsHuman records that nobody can say whether the fix ran, so it was left alone.
type NeedsHuman struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

type Recheck struct {
	Healthy bool   `json:"healthy"`
	Note    string `json:"note"`
	Millis  int64  `json:"millis"`
}

func (Started) kind() string     { return "started" }
func (Resumed) kind() string     { return "resumed" }
func (Paused) kind() string      { return "paused" }
func (Ended) kind() string       { return "ended" }
func (ModelIntent) kind() string { return "model_intent" }
func (ModelResult) kind() string { return "model_result" }
func (ModelFailed) kind() string { return "model_failed" }
func (Rejected) kind() string    { return "rejected" }
func (ToolIntent) kind() string  { return "tool_intent" }
func (ToolResult) kind() string  { return "tool_result" }
func (Concluded) kind() string   { return "concluded" }
func (Approval) kind() string    { return "approval" }
func (FixIntent) kind() string   { return "fix_intent" }
func (FixResult) kind() string   { return "fix_result" }
func (NeedsHuman) kind() string  { return "needs_human" }
func (Recheck) kind() string     { return "recheck" }

var decoders = map[string]func([]byte) (Payload, error){}

func register[P Payload]() {
	var zero P
	decoders[zero.kind()] = func(b []byte) (Payload, error) {
		var p P
		err := json.Unmarshal(b, &p)
		return p, err
	}
}

func init() {
	register[Started]()
	register[Resumed]()
	register[Paused]()
	register[Ended]()
	register[ModelIntent]()
	register[ModelResult]()
	register[ModelFailed]()
	register[Rejected]()
	register[ToolIntent]()
	register[ToolResult]()
	register[Concluded]()
	register[Approval]()
	register[FixIntent]()
	register[FixResult]()
	register[NeedsHuman]()
	register[Recheck]()
}

// encode leaves <, > and & alone, so queries stay readable in the journal and in prompts.
func encode(p Payload) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	err := e.Encode(p)
	return bytes.TrimSpace(b.Bytes()), err
}

func decode(kind string, b []byte) (Payload, error) {
	d, ok := decoders[kind]
	if !ok {
		return nil, fmt.Errorf("journal: unknown event kind %q", kind)
	}
	return d(b)
}
