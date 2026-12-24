package logql

import (
	"strings"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/incident"
)

type node interface {
	match(*incident.LogLine) bool
	String() string
}

type andNode struct{ left, right node }
type orNode struct{ left, right node }
type notNode struct{ inner node }

type compareNode struct{ field, op, value string }

type timeNode struct {
	field, op string
	ref       time.Time
}

type inNode struct {
	field  string
	values []string
}

type containsNode struct{ field, value string }
type existsNode struct{ field string }

func (n *andNode) String() string { return "(" + n.left.String() + " AND " + n.right.String() + ")" }
func (n *orNode) String() string  { return "(" + n.left.String() + " OR " + n.right.String() + ")" }
func (n *notNode) String() string { return "NOT " + n.inner.String() }

func (n *compareNode) String() string { return fieldName(n.field) + " " + n.op + " " + quote(n.value) }

func (n *timeNode) String() string {
	return n.field + " " + n.op + " " + quote(n.ref.UTC().Format(time.RFC3339Nano))
}

func (n *inNode) String() string {
	quoted := make([]string, len(n.values))
	for i, v := range n.values {
		quoted[i] = quote(v)
	}
	return fieldName(n.field) + " IN (" + strings.Join(quoted, ", ") + ")"
}

func (n *containsNode) String() string { return fieldName(n.field) + " CONTAINS " + quote(n.value) }
func (n *existsNode) String() string   { return "EXISTS " + fieldName(n.field) }

func fieldName(f string) string {
	if f == "" || keywords[strings.ToUpper(f)] ||
		strings.ContainsFunc(f, func(r rune) bool { return !isWordRune(r) }) {
		return quote(f)
	}
	return f
}
