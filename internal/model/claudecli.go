package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
)

// ClaudeCLI asks the locally installed Claude Code, using its owner's own login.
// It is for the owner's runs on their own machine; anyone else should use AnthropicAPI.
type ClaudeCLI struct {
	Model string
	Path  string // default "claude", found on PATH
}

func (c *ClaudeCLI) Name() string { return c.Model }

type cliResult struct {
	IsError          bool            `json:"is_error"`
	Subtype          string          `json:"subtype"`
	APIStatus        int             `json:"api_error_status"`
	Result           string          `json:"result"`
	StructuredOutput json.RawMessage `json:"structured_output"`
	TotalCostUSD     float64         `json:"total_cost_usd"`
	Usage            apiUsage        `json:"usage"`
}

func (c *ClaudeCLI) Complete(ctx context.Context, r agentapi.Request) (agentapi.Response, error) {
	// An empty directory gives the CLI no project files to pick up.
	dir, err := os.MkdirTemp("", "oncall-claude-")
	if err != nil {
		return agentapi.Response{}, err
	}
	defer os.RemoveAll(dir)

	path := c.Path
	if path == "" {
		path = "claude"
	}
	cmd := exec.CommandContext(ctx, path, "-p",
		"--model", c.Model,
		"--system-prompt", r.System,
		"--tools", "",
		"--json-schema", string(r.Schema),
		"--output-format", "json",
		"--no-session-persistence", "--safe-mode", "--strict-mcp-config")
	cmd.Dir = dir
	// With an API key in its environment the CLI would bill that key instead of using the login.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "ANTHROPIC_API_KEY=")
	})
	cmd.Stdin = strings.NewReader(strings.ReplaceAll(r.Prompt, CacheBreak, ""))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	killGroupOnCancel(cmd)
	cmd.WaitDelay = 5 * time.Second

	start := time.Now()
	runErr := cmd.Run()
	killGroup(cmd) // anything it left running
	if errors.Is(runErr, exec.ErrWaitDelay) {
		runErr = nil // it finished properly, but a child kept its output open
	}
	resp := agentapi.Response{Latency: time.Since(start)}
	if ctx.Err() != nil {
		return resp, ctx.Err()
	}
	if errors.Is(runErr, exec.ErrNotFound) || errors.Is(runErr, os.ErrNotExist) {
		return resp, &Error{Kind: Permanent, Msg: "Claude Code is not installed", Err: runErr}
	}

	var out cliResult
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		return resp, &Error{Kind: Transient, Msg: "claude printed no result: " + clip(strings.TrimSpace(stderr.String()), 300), Err: errors.Join(runErr, err)}
	}
	resp.Usage = out.Usage.total()
	resp.Usage.EstimatedCostUSD = out.TotalCostUSD
	if out.IsError || runErr != nil {
		return resp, &Error{Kind: out.errorKind(), Msg: fmt.Sprintf("claude failed (%s, status %d): %s", out.Subtype, out.APIStatus, clip(out.Result, 300)), Err: runErr}
	}
	if len(out.StructuredOutput) == 0 || string(out.StructuredOutput) == "null" {
		return resp, &Error{Kind: BadReply, Msg: "no structured output; the model said: " + clip(out.Result, 300)}
	}
	resp.JSON = out.StructuredOutput
	return resp, nil
}

func (r cliResult) errorKind() Kind {
	msg := strings.ToLower(r.Result)
	has := func(subs ...string) bool {
		return slices.ContainsFunc(subs, func(s string) bool { return strings.Contains(msg, s) })
	}
	switch {
	case strings.Contains(r.Subtype, "structured_output"):
		return BadReply
	// Subscription limits arrive as a sentence, without a status.
	case r.APIStatus == 429, has("hit your", "limit reached", "rate limit", "usage limit"):
		return RateLimited
	case has("not logged in", "/login", "invalid api key", "authentication"):
		return Permanent
	case r.APIStatus >= 400 && r.APIStatus < 500 && r.APIStatus != 408 && r.APIStatus != 409:
		return Permanent
	}
	return Transient
}
