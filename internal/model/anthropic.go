package model

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
)

// AnthropicAPI calls the Messages API with an API key.
//
// UNTESTED AGAINST THE LIVE API: it was written from the official docs on 2026-12-24 and is
// covered only by tests against a fake server, because no key was available.
type AnthropicAPI struct {
	Model     string
	Key       string // ANTHROPIC_API_KEY
	BaseURL   string // default https://api.anthropic.com
	MaxTokens int    // default 16000; the model's thinking counts towards it
}

const (
	anthropicVersion = "2026-10-21"
	defaultMaxTokens = 16000
	maxAPIBody       = 16 << 20
)

// Refusing redirects matters: Go would resend x-api-key to wherever it was sent.
var apiClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (a AnthropicAPI) Name() string { return a.Model }

// String and GoString keep the key out of logs and %v.
func (a AnthropicAPI) String() string   { return "AnthropicAPI(" + a.Model + ")" }
func (a AnthropicAPI) GoString() string { return a.String() }

type cacheControl struct {
	Type string `json:"type"`
}

type block struct {
	Type         string        `json:"type"`
	Text         string        `json:"text"`
	CacheControl *cacheControl `json:"cache_control,omitempty"`
}

type apiMessage struct {
	Role    string  `json:"role"`
	Content []block `json:"content"`
}

type apiFormat struct {
	Type   string          `json:"type"`
	Schema json.RawMessage `json:"schema"`
}

type apiRequest struct {
	Model        string       `json:"model"`
	MaxTokens    int          `json:"max_tokens"`
	System       []block      `json:"system,omitempty"`
	Messages     []apiMessage `json:"messages"`
	OutputConfig struct {
		Format apiFormat `json:"format"`
	} `json:"output_config"`
}

type apiUsage struct {
	Input      int `json:"input_tokens"`
	CacheRead  int `json:"cache_read_input_tokens"`
	CacheWrite int `json:"cache_creation_input_tokens"`
	Output     int `json:"output_tokens"`
}

// total folds the API's three separate input counts into one.
func (u apiUsage) total() agentapi.Usage {
	return agentapi.Usage{InputTokens: u.Input + u.CacheRead + u.CacheWrite, CachedTokens: u.CacheRead, OutputTokens: u.Output}
}

func (a AnthropicAPI) request(r agentapi.Request) ([]byte, error) {
	schema, err := portableSchema(r.Schema)
	if err != nil {
		return nil, err
	}
	out := apiRequest{Model: a.Model, MaxTokens: a.MaxTokens}
	if out.MaxTokens == 0 {
		out.MaxTokens = defaultMaxTokens
	}
	cached := &cacheControl{Type: "ephemeral"}
	if r.System != "" {
		out.System = []block{{Type: "text", Text: r.System, CacheControl: cached}}
	}
	// Everything before the last break is repeated next time, so the breakpoint goes there. The
	// API then finds the longest prefix that an earlier request wrote.
	var blocks []block
	for part := range strings.SplitSeq(r.Prompt, CacheBreak) {
		if part != "" {
			blocks = append(blocks, block{Type: "text", Text: part})
		}
	}
	if n := len(blocks); n > 1 {
		blocks[n-2].CacheControl = cached
	}
	out.Messages = []apiMessage{{Role: "user", Content: blocks}}
	out.OutputConfig.Format = apiFormat{Type: "json_schema", Schema: schema}
	return json.Marshal(out)
}

func (a AnthropicAPI) Complete(ctx context.Context, r agentapi.Request) (agentapi.Response, error) {
	var resp agentapi.Response
	if a.Key == "" {
		return resp, &Error{Kind: Permanent, Msg: "ANTHROPIC_API_KEY is not set"}
	}
	body, err := a.request(r)
	if err != nil {
		return resp, &Error{Kind: Permanent, Msg: "build request", Err: err}
	}
	base := a.BaseURL
	if base == "" {
		base = "https://api.anthropic.com"
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return resp, &Error{Kind: Permanent, Msg: "build request", Err: err}
	}
	hr.Header.Set("content-type", "application/json")
	hr.Header.Set("anthropic-version", anthropicVersion)
	hr.Header.Set("x-api-key", a.Key)

	start := time.Now()
	res, err := apiClient.Do(hr)
	if err != nil {
		if ctx.Err() != nil {
			return resp, ctx.Err()
		}
		return resp, &Error{Kind: Transient, Msg: "request failed", Err: err}
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxAPIBody))
	resp.Latency = time.Since(start)
	if ctx.Err() != nil {
		return resp, ctx.Err()
	}
	if err != nil {
		return resp, &Error{Kind: Transient, Msg: "response cut off", Err: err}
	}
	if res.StatusCode != http.StatusOK {
		return resp, statusError(res, data)
	}

	var msg struct {
		Content    []block  `json:"content"`
		StopReason string   `json:"stop_reason"`
		Usage      apiUsage `json:"usage"`
	}
	if err := json.Unmarshal(data, &msg); err != nil {
		return resp, &Error{Kind: Transient, Msg: "unreadable response", Err: err}
	}
	resp.Usage = msg.Usage.total()
	resp.Usage.EstimatedCostUSD = estimateCost(a.Model, msg.Usage)
	var text strings.Builder
	for _, b := range msg.Content {
		if b.Type == "text" {
			text.WriteString(b.Text)
		}
	}
	// Only end_turn promises JSON that matches the schema.
	if msg.StopReason != "end_turn" {
		return resp, &Error{Kind: BadReply, Msg: fmt.Sprintf("the reply stopped early (%s): %s", msg.StopReason, clip(text.String(), 300))}
	}
	resp.JSON = json.RawMessage(text.String())
	return resp, nil
}

func statusError(res *http.Response, body []byte) error {
	var env struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
		RequestID string `json:"request_id"`
	}
	_ = json.Unmarshal(body, &env) // a proxy's error page isn't JSON; the status is enough
	e := &Error{Msg: fmt.Sprintf("API status %d %s: %s (%s)", res.StatusCode, env.Error.Type, clip(env.Error.Message, 300), env.RequestID)}
	if s, err := strconv.ParseFloat(res.Header.Get("retry-after"), 64); err == nil && s > 0 {
		e.RetryAfter = time.Duration(s * float64(time.Second))
	}
	retry := res.Header.Get("x-should-retry")
	switch code := res.StatusCode; {
	case code == http.StatusTooManyRequests:
		e.Kind = RateLimited
	case retry == "true":
		e.Kind = Transient
	case retry == "false":
		e.Kind = Permanent
	case code >= 500, code == http.StatusRequestTimeout, code == http.StatusConflict:
		e.Kind = Transient
	default:
		e.Kind = Permanent
	}
	return e
}

// USD per million tokens, from the official pricing page on 2026-12-24.
type price struct{ in, write, read, out float64 }

// PlainCost is the list price of one call that doesn't use the prompt cache.
func PlainCost(model string, in, out int) float64 {
	return estimateCost(model, apiUsage{Input: in, Output: out})
}

func estimateCost(model string, u apiUsage) float64 {
	var p price
	switch model {
	case Haiku:
		p = price{0.10, 0.125, 0.01, 0.50}
		if u.Input+u.CacheRead+u.CacheWrite > 100_000 {
			p = price{0.50, 0.625, 0.05, 2.50}
		}
	case Sonnet:
		p = price{2, 2.50, 0.10, 10}
	}
	return (float64(u.Input)*p.in + float64(u.CacheWrite)*p.write + float64(u.CacheRead)*p.read + float64(u.Output)*p.out) / 1e6
}
