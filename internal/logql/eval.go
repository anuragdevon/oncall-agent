package logql

import (
	"cmp"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/incident"
)

func (n *andNode) match(l *incident.LogLine) bool { return n.left.match(l) && n.right.match(l) }
func (n *orNode) match(l *incident.LogLine) bool  { return n.left.match(l) || n.right.match(l) }
func (n *notNode) match(l *incident.LogLine) bool { return !n.inner.match(l) }

func (n *existsNode) match(l *incident.LogLine) bool {
	_, ok := Lookup(l, n.field)
	return ok
}

func (n *containsNode) match(l *incident.LogLine) bool {
	v, ok := Lookup(l, n.field)
	return ok && strings.Contains(strings.ToLower(Text(v)), strings.ToLower(n.value))
}

func (n *inNode) match(l *incident.LogLine) bool {
	v, ok := Lookup(l, n.field)
	if !ok {
		return false
	}
	for _, want := range n.values {
		if equal(n.field, v, want) {
			return true
		}
	}
	return false
}

func (n *timeNode) match(l *incident.LogLine) bool { return holds(n.op, CompareTime(l.Time, n.ref)) }

func (n *compareNode) match(l *incident.LogLine) bool {
	v, ok := Lookup(l, n.field)
	switch n.op {
	case "=":
		return ok && equal(n.field, v, n.value)
	case "!=": // exactly NOT =, so a line without the field matches rather than vanishing
		return !ok || !equal(n.field, v, n.value)
	}
	if !ok {
		return false
	}
	c, comparable := order(n.field, v, n.value)
	return comparable && holds(n.op, c)
}

func holds(op string, c int) bool {
	switch op {
	case "=":
		return c == 0
	case "!=":
		return c != 0
	case "<":
		return c < 0
	case ">":
		return c > 0
	case "<=":
		return c <= 0
	default:
		return c >= 0
	}
}

func equal(field string, v any, want string) bool {
	if strings.EqualFold(Text(v), want) {
		return true
	}
	if a, ok := number(v); ok {
		b, ok := parseNumber(want)
		return ok && a == b
	}
	if strings.EqualFold(field, "level") {
		a, ok := LevelRank(Text(v))
		b, ok2 := LevelRank(want)
		return ok && ok2 && a == b
	}
	return false
}

// order compares like with like: levels by severity, then numbers, durations, timestamps and
// finally text. A number against text has no order.
func order(field string, v any, want string) (c int, ok bool) {
	have := Text(v)
	if strings.EqualFold(field, "level") {
		a, ok1 := LevelRank(have)
		b, ok2 := LevelRank(want)
		return cmp.Compare(a, b), ok1 && ok2
	}
	a, aNum := parseNumber(have)
	b, bNum := parseNumber(want)
	if aNum || bNum {
		return cmp.Compare(a, b), aNum && bNum
	}
	da, errA := time.ParseDuration(have)
	db, errB := time.ParseDuration(want)
	if errA == nil || errB == nil {
		return cmp.Compare(da, db), errA == nil && errB == nil
	}
	ta, errA := time.Parse(time.RFC3339, have)
	tb, errB := time.Parse(time.RFC3339, want)
	if errA == nil && errB == nil {
		return ta.Compare(tb), true
	}
	return strings.Compare(strings.ToLower(have), strings.ToLower(want)), true
}

// LevelRank orders levels by severity and accepts the common aliases.
func LevelRank(level string) (rank int, ok bool) {
	switch strings.ToLower(level) {
	case "trace":
		return 0, true
	case "debug":
		return 1, true
	case "info":
		return 2, true
	case "warn", "warning":
		return 3, true
	case "error", "err":
		return 4, true
	case "fatal", "critical", "panic":
		return 5, true
	}
	return 0, false
}

func isTimeField(f string) bool {
	switch strings.ToLower(f) {
	case "time", "ts", "timestamp", "@timestamp":
		return true
	}
	return false
}

// Lookup finds a built-in (id, time, service, level, msg) or a structured field, following dots
// into nested objects. A JSON null counts as missing.
func Lookup(l *incident.LogLine, name string) (any, bool) {
	switch strings.ToLower(name) {
	case "id":
		return l.ID, true
	case "service":
		return l.Service, true
	case "level":
		return l.Level, true
	case "msg":
		return l.Msg, true
	}
	if isTimeField(name) {
		return l.Time.UTC().Format(time.RFC3339Nano), true
	}
	if v, ok := lookupPath(l.Fields, name); ok {
		return v, true
	}
	if strings.EqualFold(name, "message") {
		return l.Msg, true
	}
	return nil, false
}

func lookupPath(m map[string]any, path string) (any, bool) {
	if v, ok := m[path]; ok {
		return v, v != nil
	}
	for i := range len(path) {
		if path[i] != '.' {
			continue
		}
		if inner, ok := m[path[:i]].(map[string]any); ok {
			if v, ok := lookupPath(inner, path[i+1:]); ok {
				return v, true
			}
		}
	}
	return nil, false
}

// Text renders a field value the way queries see it.
func Text(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case bool:
		return strconv.FormatBool(t)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

// number reports the value of a field that is a number, not text that looks like one.
func number(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case string, bool, nil, map[string]any, []any:
		return 0, false
	}
	return parseNumber(Text(v)) // ints and json.Number
}

func parseNumber(s string) (float64, bool) {
	f, err := strconv.ParseFloat(s, 64)
	return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
}
