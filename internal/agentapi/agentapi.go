// Package agentapi holds the types shared by the loop, tools, store, evals and replays.
package agentapi

import (
	"context"
	"encoding/json"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/incident"
)

// Action is the model's single choice for a step: call a tool, or conclude.
type Action struct {
	Thought string          `json:"thought"` // one or two sentences, shown in the UI
	Tool    string          `json:"tool"`    // a tool name, or "conclude"
	Args    json.RawMessage `json:"args"`    // for "conclude", a Report
}

type Report struct {
	Service    string         `json:"service"`
	Cause      incident.Cause `json:"cause"`
	Summary    string         `json:"summary"`
	Evidence   []Citation     `json:"evidence"`
	Fix        incident.Fix   `json:"fix"`
	Confidence float64        `json:"confidence"` // 0..1
}

type Citation struct {
	ID  string `json:"id"` // L.., M:.., D.., C..
	Why string `json:"why"`
}

type Usage struct {
	InputTokens      int     `json:"input_tokens"` // includes cached
	CachedTokens     int     `json:"cached_tokens"`
	OutputTokens     int     `json:"output_tokens"`
	EstimatedCostUSD float64 `json:"estimated_cost_usd"`
}

func (u *Usage) Add(o Usage) {
	u.InputTokens += o.InputTokens
	u.CachedTokens += o.CachedTokens
	u.OutputTokens += o.OutputTokens
	u.EstimatedCostUSD += o.EstimatedCostUSD
}

type Request struct {
	System string
	Prompt string
	Schema json.RawMessage // JSON Schema the reply must satisfy
}

type Response struct {
	JSON    json.RawMessage
	Usage   Usage
	Latency time.Duration
}

// Model returns one schema-shaped reply. It never runs tools itself.
type Model interface {
	Name() string
	Complete(ctx context.Context, r Request) (Response, error)
}

type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"schema"`
}

// ToolResult.Refs lists the evidence IDs the agent has now seen; only those may be cited.
type ToolResult struct {
	Text    string   `json:"text"`
	Refs    []string `json:"refs,omitempty"`
	IsError bool     `json:"is_error,omitempty"`
}

// Toolbox is read-only by construction.
type Toolbox interface {
	Specs() []ToolSpec
	Call(ctx context.Context, name string, args json.RawMessage) ToolResult
}
