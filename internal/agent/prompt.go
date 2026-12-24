package agent

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/model"
	"github.com/anuragdevon/oncall-agent/internal/store"
)

const (
	maxResultChars = 16_000 // one tool result
	compactAbove   = 80_000 // whole transcript
	keepWhole      = 4      // newest entries never shortened
	shortChars     = 600
	shortRefs      = 40
	stepsToWarn    = 3
)

// prompt lays out the incident, then the transcript, then a tail that changes every time.
// Everything before the tail only grows, so providers can reuse their cache of it.
func (s *state) prompt() string {
	var b strings.Builder
	writeIncident(&b, s.started)
	b.WriteString(model.CacheBreak)
	for i, t := range s.turns {
		if i < s.folded {
			b.WriteString(t.short)
		} else {
			b.WriteString(t.full)
		}
		b.WriteString(model.CacheBreak)
	}
	s.writeTail(&b)
	return b.String()
}

// oneLine keeps alert text from starting a section of its own in the prompt.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, s)
}

func writeIncident(b *strings.Builder, st store.Started) {
	in := st.Incident
	fmt.Fprintf(b, "# Alert\n%s\nService: %s\nFired at: %s\nDetail: %s\n",
		oneLine(in.Alert.Title), oneLine(in.Alert.Service), in.Alert.FiredAt.UTC().Format(time.RFC3339), oneLine(in.Alert.Detail))
	fmt.Fprintf(b, "\nEvidence covers %s to %s.\n\n# Services\n", in.Start.UTC().Format(time.RFC3339), in.End.UTC().Format(time.RFC3339))
	for _, svc := range in.Services {
		deps := "nothing"
		if len(svc.DependsOn) > 0 {
			deps = strings.Join(svc.DependsOn, ", ")
		}
		fmt.Fprintf(b, "- %s depends on %s\n", svc.Name, deps)
	}
	b.WriteString("\n# Investigation so far\n")
}

func (s *state) writeTail(b *strings.Builder) {
	bud := s.started.Budget
	if len(s.turns) == 0 {
		b.WriteString("Nothing yet.\n")
	}
	fmt.Fprintf(b, "\n# Next\nStep %d of %d.", s.steps+1, bud.MaxSteps)
	left := bud.MaxSteps - s.steps
	used := s.usage.InputTokens + s.usage.OutputTokens
	switch {
	case s.lastStep():
		b.WriteString(" This is the last step: you must conclude now, with your best supported explanation and an honest confidence.")
	case left <= stepsToWarn, used > bud.MaxTokens*3/4, s.active > bud.MaxWall*3/4:
		b.WriteString(" The budget is nearly used up. Conclude now unless one more call could change your answer.")
	}
	if s.rejects > 0 {
		b.WriteString(" Your last reply was rejected for the reason above; correct it.")
	}
	fmt.Fprintf(b, "\nReply with one action.\n[turn %d]", s.turn)
}

var turnMark = regexp.MustCompile(`\[turn (\d+)\]$`)

// Turn reads back how many replies the run had received when the prompt was built. It lets
// model.Scripted continue in the right place after a resume.
func Turn(r agentapi.Request) int {
	n := -1
	if m := turnMark.FindStringSubmatch(r.Prompt); m != nil {
		fmt.Sscan(m[1], &n)
	}
	return n
}

func renderStep(step int, a agentapi.Action, text string, isError bool) string {
	status := ""
	if isError {
		status = ` error="true"`
	}
	return fmt.Sprintf("\n## Step %d\nThought: %s\nCall: %s %s\n<tool_output step=\"%d\"%s>\n%s\n</tool_output>\n",
		step, clean(a.Thought), a.Tool, clean(string(a.Args)), step, status, clean(text))
}

func renderRejection(d store.Rejected) string {
	var b strings.Builder
	b.WriteString("\n## Rejected reply\n")
	if d.Action != nil {
		fmt.Fprintf(&b, "Call: %s %s\n", clean(d.Action.Tool), clean(cut(string(d.Action.Args), shortChars)))
	}
	fmt.Fprintf(&b, "Reason: %s\n", clean(d.Reason))
	return b.String()
}

var outputTag = regexp.MustCompile(`(?i)<(/?\s*tool_output)`)

// clean stops outside text from closing its wrapper or faking a cache marker.
func clean(s string) string {
	return outputTag.ReplaceAllString(strings.ReplaceAll(s, model.CacheBreak, ""), "&lt;$1")
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// capResult cuts at a line end, so that no ID is left half shown.
func capResult(text string) (_ string, wasCut bool) {
	if len(text) <= maxResultChars {
		return text, false
	}
	head := cut(text, maxResultChars)
	if i := strings.LastIndexByte(head, '\n'); i > 0 {
		head = head[:i]
	}
	return fmt.Sprintf("%s\n[%d more characters not shown. Narrow the request to see them.]", head, len(text)-len(head)), true
}

func shorten(text string, refs []string) string {
	if len(text) <= shortChars {
		return text
	}
	more := ""
	if len(refs) > shortRefs {
		refs, more = refs[:shortRefs], " and more"
	}
	return fmt.Sprintf("%s\n[shortened to save space. IDs in this result: %s%s. Repeat the call to read it again.]",
		cut(text, shortChars), strings.Join(refs, ", "), more)
}

var idToken = regexp.MustCompile(`[A-Za-z0-9_:.\-/]+`)

// visibleRefs keeps the IDs that appear as whole words in text.
func visibleRefs(text string, refs []string) []string {
	words := map[string]bool{}
	for _, w := range idToken.FindAllString(text, -1) {
		words[strings.TrimRight(w, ":.")] = true
	}
	var out []string
	for _, id := range refs {
		if words[id] {
			out = append(out, id)
		}
	}
	return out
}
