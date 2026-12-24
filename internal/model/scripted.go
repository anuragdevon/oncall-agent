package model

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
)

type Reply struct {
	JSON string
	Err  error
}

// Scripted replays canned replies, for tests and the offline demo.
type Scripted struct {
	// Pick chooses the reply for a request. By default replies are used in call order, which is
	// wrong for a resumed run: a new process has to continue, not start over.
	Pick func(agentapi.Request) int

	name    string
	replies []Reply
	mu      sync.Mutex
	calls   int
}

func NewScripted(name string, replies ...Reply) *Scripted {
	return &Scripted{name: name, replies: replies}
}

func (s *Scripted) Name() string { return s.name }

func (s *Scripted) Complete(ctx context.Context, r agentapi.Request) (agentapi.Response, error) {
	if err := ctx.Err(); err != nil {
		return agentapi.Response{}, err
	}
	s.mu.Lock()
	i := s.calls
	s.calls++
	s.mu.Unlock()
	if s.Pick != nil {
		i = s.Pick(r)
	}
	if i < 0 || i >= len(s.replies) {
		return agentapi.Response{}, &Error{Kind: Permanent, Msg: fmt.Sprintf("the script has no reply %d", i+1)}
	}
	if err := s.replies[i].Err; err != nil {
		return agentapi.Response{}, err
	}
	// Roughly four characters a token, so budgets behave as they would with a real model.
	return agentapi.Response{
		JSON:  json.RawMessage(s.replies[i].JSON),
		Usage: agentapi.Usage{InputTokens: (len(r.System) + len(r.Prompt)) / 4, OutputTokens: len(s.replies[i].JSON)/4 + 1},
	}, nil
}
