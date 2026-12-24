// Command oncall investigates incidents, runs approved fixes and measures itself.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/incident"
	"github.com/anuragdevon/oncall-agent/internal/mcpserver"
	"github.com/anuragdevon/oncall-agent/internal/model"
	"github.com/anuragdevon/oncall-agent/internal/store"
)

const usage = `usage: oncall <command> [flags]

  investigate -incident inc-01     find the cause from a recorded incident
  investigate -live 127.0.0.1:7341 find the cause in a running shop (see: shop run)
  resume -run ID                   continue after a crash or a rate limit
  approve -run ID -live ADDR       review the suggested fix, run it, check recovery
  settle -run ID -ran yes|no       say whether a fix ran, when nobody could tell
  mcp -incident inc-01             serve the investigation tools over stdio
  eval                             score the agent and the baseline
  export                           write recordings and results for the web page
  report                           print the results as Markdown

Run "oncall <command> -h" for flags. Models: claude-haiku-5-5 (default), claude-sonnet-5-6.
With ANTHROPIC_API_KEY set the Messages API is used; otherwise your own Claude Code login.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cmds := map[string]func(context.Context, []string) error{
		"investigate": investigate, "resume": resume, "approve": approve, "settle": settle, "mcp": serveMCP,
		"eval": eval, "export": export, "report": report,
	}
	if len(os.Args) < 2 || cmds[os.Args[1]] == nil {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err := cmds[os.Args[1]](ctx, os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "oncall:", cleanLines(err.Error()))
		os.Exit(1)
	}
}

func newModel(name string) agentapi.Model {
	if key := os.Getenv("ANTHROPIC_API_KEY"); key != "" {
		return &model.AnthropicAPI{Model: name, Key: key}
	}
	return &model.ClaudeCLI{Model: name}
}

func openStore(dir string) (*store.Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return store.Open(filepath.Join(dir, "journal.db"))
}

func loadIncident(root, id string) (*incident.Snapshot, error) {
	if err := checkID("incident", id); err != nil {
		return nil, err
	}
	return incident.Load(filepath.Join(root, "incidents", id))
}

func serveMCP(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	id := fs.String("incident", "", "incident ID")
	root := fs.String("root", ".", "directory that holds incidents/")
	fs.Parse(args)
	snap, err := loadIncident(*root, *id)
	if err != nil {
		return err
	}
	return mcpserver.Serve(ctx, snap)
}
