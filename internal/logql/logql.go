// Package logql is a small filter language for log lines:
//
//	level = error AND (service = payments OR http.status >= 500)
//
// It is adapted from github.com/anuragdevon/logq (internal/query). Bugs fixed on the way,
// each covered by a test named after it:
//
//   - "SINCE 30m AGO", the documented form, never parsed: 30m was split into 30 and m.
//     Days (2d) were documented but unsupported, and 1.5 was cut to one minute.
//   - SINCE compared against the wall clock and ignored which field it was given.
//   - Escapes in quoted strings were skipped over but left in the value.
//   - Words were read byte by byte, so non-ASCII text such as café was rejected.
//   - Errors reported where a word ended rather than where it began.
//   - NOT NOT x was rejected.
//   - IN () and IN (a b) were accepted.
//   - field != x was false when the field was missing, though NOT IN and NOT CONTAINS were true.
//   - = compared numerically but IN compared text, so 500 matched "= 500.0" and not "IN (500.0)".
//     Text fields that merely look numeric were equal too: "007" = 7, "1e3" = 1000.
//   - A number compared with < or > against text fell back to alphabetical order, so 503 < abc
//     was true. level >= warn was alphabetical too.
//   - Times were compared as text, which misorders fractional seconds.
//   - Large fractional numbers were rendered as 1.2345675e+06, so CONTAINS missed them.
//   - A path through a key that itself contains a dot (a.b then c) was not found.
//   - Nesting depth was unbounded.
package logql

import (
	"fmt"

	"github.com/anuragdevon/oncall-agent/internal/incident"
)

const (
	// Example is a valid query, quoted in every syntax error.
	Example = `level = error AND msg CONTAINS "timeout"`

	maxLength = 2000 // also bounds the depth of a long AND/OR chain
	maxDepth  = 50
)

// SyntaxError is written for the model that sent the query.
type SyntaxError struct {
	Pos    int // byte offset in the query
	Reason string
}

func (e *SyntaxError) Error() string {
	return fmt.Sprintf("invalid query at character %d: %s. Valid example: %s", e.Pos+1, e.Reason, Example)
}

func errAt(pos int, format string, args ...any) *SyntaxError {
	return &SyntaxError{Pos: pos, Reason: fmt.Sprintf(format, args...)}
}

// Query is a parsed filter. It is immutable and safe for concurrent use.
type Query struct {
	root   node // nil matches everything
	fields []string
}

// Match reports whether the line satisfies the query.
func (q *Query) Match(l *incident.LogLine) bool {
	return q == nil || q.root == nil || q.root.match(l)
}

// Fields lists the distinct field names the query mentions, in order.
func (q *Query) Fields() []string { return q.fields }

// String returns a normalised query that parses to the same filter.
func (q *Query) String() string {
	if q == nil || q.root == nil {
		return ""
	}
	return q.root.String()
}
