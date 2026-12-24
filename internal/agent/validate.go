package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/incident"
	"github.com/anuragdevon/oncall-agent/internal/store"
)

const concludeTool = "conclude"

// Errors in this file are read by the model, so each says what to do instead.

// parseAction returns the action alongside an error when there is something worth showing.
func parseAction(reply *store.ModelResult) (*agentapi.Action, error) {
	if reply.Problem != "" {
		return nil, fmt.Errorf("no usable reply: %s", reply.Problem)
	}
	var a agentapi.Action
	if err := json.Unmarshal([]byte(reply.Reply), &a); err != nil {
		return nil, fmt.Errorf("the reply is not valid JSON for an action (%v). It began: %.*q", err, replyPreview, reply.Reply)
	}
	if a.Tool == "" {
		return nil, errors.New(`the reply has no "tool". Send one object with "thought", "tool" and "args"`)
	}
	args, err := canonicalArgs(a.Args)
	if err != nil {
		a.Args = nil
		return &a, err
	}
	a.Args = args
	return &a, nil
}

// canonicalArgs gives equal arguments equal bytes. Models sometimes send the object as a string
// of JSON; the meaning is clear, so it is accepted.
func canonicalArgs(raw json.RawMessage) (json.RawMessage, error) {
	var s string
	if json.Unmarshal(raw, &s) == nil && strings.HasPrefix(strings.TrimSpace(s), "{") {
		raw = json.RawMessage(s)
	}
	if len(raw) == 0 || string(raw) == "null" {
		return json.RawMessage("{}"), nil
	}
	var m map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&m); err != nil {
		return nil, errors.New("args must be a JSON object")
	}
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false) // queries contain < and >, and the model reads them back
	err := e.Encode(m)
	return bytes.TrimSpace(b.Bytes()), err
}

func callKey(a agentapi.Action) string { return a.Tool + " " + string(a.Args) }

func (r *runner) checkCall(a *agentapi.Action) error {
	names := make([]string, 0, len(r.st.started.Tools))
	for _, t := range r.st.started.Tools {
		names = append(names, t.Name)
	}
	if !slices.Contains(names, a.Tool) {
		return fmt.Errorf("there is no tool called %q. Use one of %s, or %s", a.Tool, strings.Join(names, ", "), concludeTool)
	}
	if r.st.lastStep() {
		return fmt.Errorf("no tool calls are left. The only action accepted now is %q", concludeTool)
	}
	if step, ok := r.st.repeatOf(callKey(*a)); ok {
		return fmt.Errorf("you already made this exact call at step %d, and the evidence doesn't change. Read that result, or ask something different", step)
	}
	return nil
}

func (r *runner) checkReport(args json.RawMessage) (*agentapi.Report, error) {
	var rep agentapi.Report
	if err := json.Unmarshal(args, &rep); err != nil {
		return nil, fmt.Errorf("the report doesn't match its schema: %v", err)
	}
	if _, ok := incident.Causes[rep.Cause]; !ok {
		return nil, fmt.Errorf("%q is not a known cause. Choose one from the list of causes", rep.Cause)
	}
	if err := r.checkService(rep.Service); err != nil {
		return nil, err
	}
	if strings.TrimSpace(rep.Summary) == "" {
		return nil, errors.New("the report needs a summary")
	}
	if rep.Confidence < 0 || rep.Confidence > 1 {
		return nil, fmt.Errorf("confidence must be between 0 and 1, not %v", rep.Confidence)
	}
	if len(rep.Evidence) == 0 {
		return nil, errors.New("cite at least one evidence ID that supports the report")
	}
	var unseen []string
	for _, c := range rep.Evidence {
		if !r.st.seen[c.ID] {
			unseen = append(unseen, fmt.Sprintf("%q", c.ID))
		}
	}
	if len(unseen) > 0 {
		return nil, fmt.Errorf("you cited IDs that no tool has shown you in this investigation: %s. Cite only IDs you have seen, or look them up first", strings.Join(unseen, ", "))
	}
	if err := r.checkFix(rep); err != nil {
		return nil, err
	}
	return &rep, nil
}

func (r *runner) checkService(name string) error {
	var names []string
	for _, s := range r.st.started.Incident.Services {
		if s.Name == name {
			return nil
		}
		names = append(names, s.Name)
	}
	return fmt.Errorf("%q is not a service in this system. Use one of %s", name, strings.Join(names, ", "))
}

func (r *runner) checkFix(rep agentapi.Report) error {
	f := rep.Fix
	switch f.Kind {
	case incident.FixNone:
		return nil
	case incident.FixRollback, incident.FixRestart, incident.FixSetConfig:
	default:
		return fmt.Errorf("%q is not a kind of fix. Use rollback, restart, set_config or none", f.Kind)
	}
	if rep.Cause == "no_fault" {
		return errors.New(`a false alarm needs no fix: use kind "none", or reconsider the cause`)
	}
	if err := r.checkService(f.Service); err != nil {
		return fmt.Errorf("the fix: %w", err)
	}
	if r.CheckFix != nil {
		if err := r.CheckFix(f); err != nil {
			return fmt.Errorf("the fix can't be done: %w", err)
		}
	}
	return nil
}
