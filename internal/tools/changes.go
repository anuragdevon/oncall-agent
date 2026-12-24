package tools

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/incident"
)

type listDeploysArgs struct {
	Service string `json:"service"`
	ID      string `json:"id"`
	Diff    bool   `json:"diff"`
}

func (b *toolbox) listDeploysTool() tool {
	return newTool("list_deploys",
		"List releases, newest first: time, service, version, previous version and summary. Set diff to include the code change; add id to see one diff at full length.",
		params{
			"service": b.serviceParam(),
			"id":      {"type": "string", "description": "Only this deploy, e.g. D1."},
			"diff":    {"type": "boolean", "description": "Include diffs, default false."},
		}, nil, b.listDeploys)
}

func (b *toolbox) listDeploys(a listDeploysArgs) agentapi.ToolResult {
	if err := b.checkService(a.Service); err != nil {
		return failf("%v", err)
	}
	var found []incident.Deploy
	for _, d := range b.snap.Deploys {
		if (a.Service == "" || d.Service == a.Service) && (a.ID == "" || d.ID == a.ID) {
			found = append(found, d)
		}
	}
	if a.ID != "" && len(found) == 0 {
		return failf("there is no deploy %s here. Call list_deploys without id to see them all", Quoted(a.ID, 40))
	}
	slices.SortStableFunc(found, func(x, y incident.Deploy) int { return y.Time.Compare(x.Time) })

	p := &page{}
	p.linef("%d deploys. %s", len(found), b.windowText())
	if len(found) > 0 {
		p.linef("%s", untrusted)
	}
	for i, d := range found {
		row := fmt.Sprintf("%s %s (%s) %s %s, previously %s: %s", d.ID, FormatTime(d.Time),
			relative(d.Time, b.snap.Meta.Alert.FiredAt), bare(d.Service, 60), bare(d.Version, 60), bare(d.Prev, 60),
			Quoted(d.Summary, 300))
		switch {
		case a.Diff && d.Diff == "":
			row += "\n  (no diff recorded)"
		case a.Diff:
			limit := 1200
			if len(found) == 1 {
				limit = p.room() - len(row) - 100
			}
			row += "\n" + diffBlock(d.Diff, limit)
		case d.Diff != "":
			row += " (diff available)"
		}
		if !p.row(row, d.ID) {
			p.linef("%d more deploys, narrow by service or id.", len(found)-i)
			break
		}
	}
	return p.result()
}

// diffBlock prefixes every line, so recorded text can't pose as part of the result.
func diffBlock(diff string, limit int) string {
	lines := strings.Split(strings.TrimRight(diff, "\n"), "\n")
	var b strings.Builder
	b.WriteString("  recorded diff, each line prefixed with |")
	for i, l := range lines {
		l = "\n  | " + printable(clip(strings.TrimRight(l, "\r"), 300))
		if b.Len()+len(l) > limit {
			fmt.Fprintf(&b, "\n  (%d more diff lines; pass id to see one deploy at full length)", len(lines)-i)
			break
		}
		b.WriteString(l)
	}
	return b.String()
}

// printable escapes control and invisible characters but, unlike Quoted, leaves quotes readable.
func printable(s string) string {
	s = strings.ReplaceAll(s, "\t", "    ")
	q := Quoted(s, len(s))
	return strings.NewReplacer(`\\`, `\`, `\"`, `"`).Replace(q[1 : len(q)-1])
}

type getConfigArgs struct {
	Service string `json:"service"`
}

func (b *toolbox) getConfigTool() tool {
	return newTool("get_config",
		"Show recorded configuration changes (with IDs, newest first) and then the current values. Only changes have IDs that can be cited.",
		params{"service": b.serviceParam()}, nil, b.getConfig)
}

func (b *toolbox) getConfig(a getConfigArgs) agentapi.ToolResult {
	if err := b.checkService(a.Service); err != nil {
		return failf("%v", err)
	}
	var changes []incident.ConfigChange
	for _, c := range b.snap.Config.Changes {
		if a.Service == "" || c.Service == a.Service {
			changes = append(changes, c)
		}
	}
	slices.SortStableFunc(changes, func(x, y incident.ConfigChange) int { return y.Time.Compare(x.Time) })

	p := &page{}
	p.linef("%d config changes. %s %s", len(changes), b.windowText(), untrusted)
	for i, c := range changes {
		row := fmt.Sprintf("%s %s (%s) %s %s: %s -> %s by %s", c.ID, FormatTime(c.Time),
			relative(c.Time, b.snap.Meta.Alert.FiredAt), bare(c.Service, 60), bare(c.Key, 80),
			Quoted(c.Old, 200), Quoted(c.New, 200), bare(c.Author, 60))
		if !p.row(row, c.ID) {
			p.linef("%d more changes, narrow by service.", len(changes)-i)
			return p.result()
		}
	}
	var rows []string
	for _, service := range slices.Sorted(maps.Keys(b.snap.Config.Current)) {
		if a.Service != "" && service != a.Service {
			continue
		}
		values := b.snap.Config.Current[service]
		for _, k := range slices.Sorted(maps.Keys(values)) {
			rows = append(rows, fmt.Sprintf("%s %s = %s", bare(service, 60), bare(k, 80), Quoted(values[k], 200)))
		}
	}
	p.linef("Current values (%d):", len(rows))
	for i, row := range rows {
		if !p.row(row) {
			p.linef("%d more values, narrow by service.", len(rows)-i)
			break
		}
	}
	return p.result()
}
