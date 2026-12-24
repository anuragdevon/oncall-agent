package tools

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/logql"
)

const (
	// MaxBytes caps the text of every result.
	MaxBytes = 6000
	// footerReserve is kept back so the closing notes always fit.
	footerReserve = 500
)

// page builds a capped result. An evidence ID enters refs only with the row that shows it.
type page struct {
	b    strings.Builder
	refs []string
}

func (p *page) linef(format string, args ...any) { fmt.Fprintf(&p.b, format+"\n", args...) }

// row adds a whole row, or nothing and false if it doesn't fit.
func (p *page) row(text string, refs ...string) bool {
	if p.b.Len()+len(text)+1 > MaxBytes-footerReserve {
		return false
	}
	p.b.WriteString(text + "\n")
	p.refs = append(p.refs, refs...)
	return true
}

// room is how much a row may still use.
func (p *page) room() int { return max(MaxBytes-footerReserve-p.b.Len()-1, 0) }

func (p *page) result() agentapi.ToolResult {
	return agentapi.ToolResult{Text: clip(strings.TrimRight(p.b.String(), "\n"), MaxBytes), Refs: p.refs}
}

func failf(format string, args ...any) agentapi.ToolResult {
	return agentapi.ToolResult{Text: clip(fmt.Sprintf(format, args...), 1500), IsError: true}
}

// FormatTime is the one time format used in results. UTC.
func FormatTime(t time.Time) string { return t.UTC().Format(logql.TimeLayout) }

// Quoted delimits recorded text, using at most max bytes of it. Newlines, control and invisible
// characters are escaped, and so are quotes, so the text can't break out of its quotes or start
// a line of its own. Escaping can grow text many times over, so the output is bounded too.
func Quoted(s string, max int) string {
	q := strconv.Quote(clip(s, max))
	for n := max / 2; len(q) > 2*max+2 && n > 0; n /= 2 {
		q = strconv.Quote(clip(s, n))
	}
	return q
}

// bare leaves simple values unquoted to save space and quotes the rest.
func bare(s string, max int) string {
	if s == "" {
		return `""`
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune("_-./:%+@", r):
		default:
			return Quoted(s, max)
		}
	}
	return clip(s, max)
}

// clip cuts s to at most max bytes, marker included, without splitting a character.
func clip(s string, max int) string {
	const marker = "...[cut]"
	if len(s) <= max {
		return s
	}
	n := max - len(marker)
	if n < 0 {
		return ""
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + marker
}

// relative states a time as an offset from the alert.
func relative(t, alert time.Time) string {
	d := t.Sub(alert).Round(time.Second)
	switch {
	case d < 0:
		return (-d).String() + " before the alert"
	case d > 0:
		return d.String() + " after the alert"
	}
	return "at the alert"
}

func num(v float64) string {
	if v >= 1000 || v <= -1000 {
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
	return strconv.FormatFloat(v, 'g', 4, 64)
}
