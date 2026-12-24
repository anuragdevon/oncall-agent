package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/incident"
)

const (
	maxSeries = 6
	buckets   = 20 // most values shown per series
)

type listMetricsArgs struct {
	Service string `json:"service"`
}

func (b *toolbox) listMetricsTool() tool {
	return newTool("list_metrics",
		"List every metric series with its ID, unit and average before and after the alert. Use get_metrics for the detail.",
		params{"service": b.serviceParam()}, nil, b.listMetrics)
}

func (b *toolbox) listMetrics(a listMetricsArgs) agentapi.ToolResult {
	if err := b.checkService(a.Service); err != nil {
		return failf("%v", err)
	}
	var found []incident.Series
	for _, s := range b.series {
		if a.Service == "" || s.Service == a.Service {
			found = append(found, s)
		}
	}
	p := &page{}
	p.linef("%d metric series. %s", len(found), b.windowText())
	if len(found) > 0 {
		p.linef("ID unit | average before the alert -> after")
	}
	for i, s := range found {
		before, after := b.aroundAlert(s.Points)
		if !p.row(fmt.Sprintf("%s %s | %s -> %s", s.ID, bare(s.Unit, 20), average(before), average(after)), s.ID) {
			p.linef("%d more series, narrow by service.", len(found)-i)
			break
		}
	}
	return p.result()
}

func (b *toolbox) aroundAlert(pts []incident.Point) (before, after []incident.Point) {
	i, _ := slices.BinarySearchFunc(pts, b.snap.Meta.Alert.FiredAt, func(p incident.Point, t time.Time) int { return p.T.Compare(t) })
	return pts[:i], pts[i:]
}

func average(pts []incident.Point) string {
	if len(pts) == 0 {
		return "no data"
	}
	return num(mean(pts))
}

// names accepts a list or, because models often send one, a single string.
type names []string

func (n *names) UnmarshalJSON(raw []byte) error {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		*n = nil
		for s := range strings.SplitSeq(one, ",") {
			if s = strings.TrimSpace(s); s != "" {
				*n = append(*n, s)
			}
		}
		return nil
	}
	var many []string
	if json.Unmarshal(raw, &many) != nil {
		return errors.New(`"series" must be a list of metric IDs`)
	}
	*n = many
	return nil
}

type getMetricsArgs struct {
	Series names  `json:"series"`
	Since  string `json:"since"`
	Until  string `json:"until"`
}

func (b *toolbox) getMetricsTool() tool {
	example := "M:service.metric_name"
	if len(b.series) > 0 {
		example = b.series[0].ID
	}
	return newTool("get_metrics",
		"Summarise up to 6 metric series: average before and after the alert, minimum and maximum, the main change in level or trend, and a downsampled series.",
		params{
			"series": {"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1, "maxItems": maxSeries,
				"description": "IDs from list_metrics, such as " + example + "."},
			"since": timeParam("Earliest"),
			"until": timeParam("Latest"),
		}, []string{"series"}, b.getMetrics)
}

func (b *toolbox) getMetrics(a getMetricsArgs) agentapi.ToolResult {
	if len(a.Series) == 0 {
		return failf("series is required: give 1 to %d IDs from list_metrics", maxSeries)
	}
	if len(a.Series) > maxSeries {
		return failf("ask for at most %d series at a time, not %d", maxSeries, len(a.Series))
	}
	s, err := b.span(a.Since, a.Until)
	if err != nil {
		return failf("%v", err)
	}
	var found []incident.Series
	var unknown []string
	for _, name := range a.Series {
		i := slices.IndexFunc(b.series, func(s incident.Series) bool {
			return s.ID == name || strings.TrimPrefix(s.ID, "M:") == name
		})
		switch {
		case i < 0:
			unknown = append(unknown, Quoted(name, 80))
		case !slices.ContainsFunc(found, func(f incident.Series) bool { return f.ID == b.series[i].ID }):
			found = append(found, b.series[i])
		}
	}
	note := "No such series: " + strings.Join(unknown, ", ") + ". Call list_metrics for the valid IDs."
	if len(found) == 0 {
		return failf("%s", note)
	}
	p := &page{}
	p.linef("%s", b.windowText())
	for i, series := range found {
		if !p.row(b.describeSeries(series, s), series.ID) {
			p.linef("%d more series not shown, ask for fewer at a time.", len(found)-i)
			break
		}
	}
	if len(unknown) > 0 {
		p.linef("%s", clip(note, 400))
	}
	return p.result()
}

func (b *toolbox) describeSeries(series incident.Series, s span) string {
	pts := slices.DeleteFunc(slices.Clone(series.Points), func(p incident.Point) bool { return !s.contains(p.T) })
	var out strings.Builder
	fmt.Fprintf(&out, "\n%s (%s), %d points\n", series.ID, bare(series.Unit, 20), len(pts))
	if len(pts) == 0 {
		out.WriteString("  no data in this time range")
		return out.String()
	}
	before, after := b.aroundAlert(pts)
	lo, hi := minMax(pts)
	fmt.Fprintf(&out, "  average: %s before the alert, %s after\n", average(before), average(after))
	fmt.Fprintf(&out, "  min %s at %s, max %s at %s\n", num(lo.V), FormatTime(lo.T), num(hi.V), FormatTime(hi.T))
	switch c := findChange(pts); c.shape {
	case step:
		fmt.Fprintf(&out, "  main change: level moved from about %s to %s at %s\n", num(c.before), num(c.after), FormatTime(c.at))
	case gradual:
		fmt.Fprintf(&out, "  main change: gradual trend from about %s to %s across the range\n", num(c.before), num(c.after))
	default:
		out.WriteString("  main change: no single step or steady trend\n")
	}
	shown := downsample(pts, buckets)
	label := "values"
	if len(shown) < len(pts) {
		label = fmt.Sprintf("values (each the average of %d points from that time)", (len(pts)+buckets-1)/buckets)
	}
	fmt.Fprintf(&out, "  %s:", label)
	for i, p := range shown {
		if i > 0 {
			out.WriteByte(',')
		}
		fmt.Fprintf(&out, " %s=%s", FormatTime(p.T), num(p.V))
	}
	return out.String()
}
