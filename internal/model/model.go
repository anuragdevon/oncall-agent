// Package model holds the adapters that turn a prompt into one schema-shaped reply.
// Adapters make a single attempt and classify what went wrong; retrying is the loop's job,
// because only the loop can journal it.
package model

import (
	"errors"
	"fmt"
	"time"
)

const (
	Haiku  = "claude-haiku-5-5"
	Sonnet = "claude-sonnet-5-6"
)

// CacheBreak marks, inside a prompt, the end of a part that later prompts will repeat exactly.
// Adapters that can cache prefixes use it; the rest remove it.
const CacheBreak = "\x1e"

type Kind string

const (
	Transient   Kind = "transient"    // worth another try shortly
	RateLimited Kind = "rate_limited" // worth another try after RetryAfter, or much later
	BadReply    Kind = "bad_reply"    // the model answered, but not with usable JSON
	Permanent   Kind = "permanent"    // someone has to fix something first
)

type Error struct {
	Kind       Kind
	Msg        string
	RetryAfter time.Duration // 0 if unknown
	Err        error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("model: %s: %v", e.Msg, e.Err)
	}
	return "model: " + e.Msg
}

func (e *Error) Unwrap() error { return e.Err }

// KindOf treats an unclassified error as transient: retries are bounded, so that costs little.
func KindOf(err error) Kind {
	if e, ok := errors.AsType[*Error](err); ok {
		return e.Kind
	}
	return Transient
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
