package evals

import (
	"cmp"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/incident"
)

var extraNames = []string{
	"search", "recommendations", "reviews", "wishlist", "accounts", "sessions", "addresses", "loyalty", "coupons",
	"pricing", "tax", "currency", "shipping", "tracking", "returns", "warehouse", "suppliers", "purchasing", "email",
	"push", "sms", "webhooks", "media", "thumbnails", "translations", "content", "banners", "experiments", "flags",
	"audit", "reports", "exports", "invoices", "ledger", "fraud", "consent", "support", "chat", "stores", "gift-cards",
	"subscriptions", "preferences", "sitemap", "feeds", "geo",
}

// MaxExtra is the most services Widen can add.
var MaxExtra = len(extraNames)

// Widen hides an incident inside a larger system by adding n healthy, slightly noisy services.
// These are generated, not recorded. The same snapshot and n always give the same result.
func Widen(in *incident.Snapshot, t incident.Truth, n int) (*incident.Snapshot, incident.Truth, error) {
	if n < 0 || n > MaxExtra {
		return nil, t, fmt.Errorf("can add 0 to %d services, not %d", MaxExtra, n)
	}
	if n == 0 {
		return in, t, nil
	}
	if len(in.Metrics) == 0 || len(in.Metrics[0].Points) == 0 {
		return nil, t, fmt.Errorf("%s has no metrics to line up with", in.Meta.ID)
	}
	var seed uint64
	for _, c := range in.Meta.ID {
		seed = seed*31 + uint64(c)
	}
	r := rand.New(rand.NewPCG(seed, uint64(n)))
	out := *in
	out.Meta.Services = slices.Clone(in.Meta.Services)
	out.Metrics = slices.Clone(in.Metrics)
	out.Logs = slices.Clone(in.Logs)
	out.Deploys = slices.Clone(in.Deploys)
	out.Config.Changes = slices.Clone(in.Config.Changes)
	out.Config.Current = map[string]map[string]string{}
	for k, v := range in.Config.Current {
		out.Config.Current[k] = v
	}
	names := extraNames[:n]
	at := func() time.Time {
		return in.Meta.Start.Add(time.Duration(r.Float64() * float64(in.Meta.End.Sub(in.Meta.Start)))).Truncate(time.Millisecond)
	}
	for i, name := range names {
		deps := []string{}
		if i > 2 {
			deps = append(deps, names[r.IntN(i)])
		}
		out.Meta.Services = append(out.Meta.Services, incident.Service{Name: name, DependsOn: deps})
		out.Metrics = append(out.Metrics, extraMetrics(r, name, in.Metrics[0].Points)...)
		for _, l := range extraLogs(r, name, at) {
			out.Logs = append(out.Logs, l)
		}
		pool := fmt.Sprint(8 << r.IntN(3))
		out.Config.Current[name] = map[string]string{"db_pool_size": pool, "timeout_ms": "1500", "log_sample": "10"}
		if r.IntN(4) == 0 {
			v := fmt.Sprintf("1.%d", 2+r.IntN(20))
			out.Deploys = append(out.Deploys, incident.Deploy{Time: at(), Service: name, Version: fmt.Sprintf("%s.%d", v, 1+r.IntN(4)),
				Prev: v + ".0", Summary: pick(r, "Tidy log fields", "Update dependencies", "Rename an internal helper", "Add a request counter")})
		}
		if r.IntN(4) == 0 {
			out.Config.Changes = append(out.Config.Changes, incident.ConfigChange{Time: at(), Service: name, Key: "log_sample",
				Old: "20", New: "10", Author: pick(r, "meera", "rohit", "farah")})
		}
	}
	// The gateway fronts some of them, so they are plausible suspects and not obvious padding.
	for i, s := range out.Meta.Services {
		if s.Name == "gateway" {
			out.Meta.Services[i].DependsOn = append(slices.Clone(s.DependsOn), names[:min(n, 12)]...)
		}
	}

	renamed := map[string]string{}
	slices.SortStableFunc(out.Logs, func(a, b incident.LogLine) int { return a.Time.Compare(b.Time) })
	for i := range out.Logs {
		id := fmt.Sprintf("L%d", i+1)
		if old := out.Logs[i].ID; old != "" {
			renamed[old] = id
		}
		out.Logs[i].ID = id
	}
	slices.SortStableFunc(out.Deploys, func(a, b incident.Deploy) int { return a.Time.Compare(b.Time) })
	for i := range out.Deploys {
		id := fmt.Sprintf("D%d", i+1)
		if old := out.Deploys[i].ID; old != "" {
			renamed[old] = id
		}
		out.Deploys[i].ID = id
	}
	slices.SortStableFunc(out.Config.Changes, func(a, b incident.ConfigChange) int { return a.Time.Compare(b.Time) })
	for i := range out.Config.Changes {
		id := fmt.Sprintf("C%d", i+1)
		if old := out.Config.Changes[i].ID; old != "" {
			renamed[old] = id
		}
		out.Config.Changes[i].ID = id
	}
	groups := make([][]string, len(t.Evidence))
	for i, g := range t.Evidence {
		groups[i] = make([]string, len(g))
		for j, id := range g {
			groups[i][j] = cmp.Or(renamed[id], id)
		}
	}
	t.Evidence = groups
	return &out, t, nil
}

func pick(r *rand.Rand, s ...string) string { return s[r.IntN(len(s))] }

func extraMetrics(r *rand.Rand, name string, times []incident.Point) []incident.Series {
	specs := []struct {
		name, unit string
		base, rel  float64 // rel: size of the noise compared with the level
	}{
		{"request_rate_rps", "requests/s", 2 + 40*r.Float64(), .12}, {"error_rate_pct", "percent", .1 + .5*r.Float64(), .6},
		{"latency_p50_ms", "ms", 4 + 30*r.Float64(), .1}, {"latency_p99_ms", "ms", 40 + 160*r.Float64(), .22},
		{"in_flight", "requests", 1 + 5*r.Float64(), .4}, {"cpu_pct", "percent", 4 + 30*r.Float64(), .15},
		{"memory_mb", "MB", 40 + 200*r.Float64(), .02}, {"db_query_p99_ms", "ms", 2 + 20*r.Float64(), .3},
		{"db_pool_in_use", "connections", 1 + 3*r.Float64(), .4}, {"restarts", "count", 0, 0},
	}
	// One service in five sees its traffic shift for ordinary reasons.
	shift, from := 1.0, len(times)
	if r.IntN(5) == 0 {
		shift, from = .7+.7*r.Float64(), r.IntN(len(times))
	}
	out := make([]incident.Series, len(specs))
	for k, s := range specs {
		drift := 0.0
		pts := make([]incident.Point, len(times))
		for i, p := range times {
			drift = .7*drift + r.NormFloat64()*s.rel*.7
			v := s.base * (1 + drift)
			if i >= from && (s.name == "request_rate_rps" || s.name == "cpu_pct" || s.name == "in_flight") {
				v *= shift
			}
			pts[i] = incident.Point{T: p.T, V: math.Round(math.Max(0, v)*100) / 100}
		}
		out[k] = incident.Series{ID: "M:" + name + "." + s.name, Service: name, Name: s.name, Unit: s.unit, Points: pts}
	}
	return out
}

func extraLogs(r *rand.Rand, name string, at func() time.Time) []incident.LogLine {
	var out []incident.LogLine
	add := func(n int, level, msg string, fields func() map[string]any) {
		for range n {
			out = append(out, incident.LogLine{Time: at(), Service: name, Level: level, Msg: msg, Fields: fields()})
		}
	}
	add(15+r.IntN(25), "info", "request", func() map[string]any {
		return map[string]any{"status": 200, "ms": 3 + r.IntN(90), "req": fmt.Sprintf("x%05d", r.IntN(99999))}
	})
	switch r.IntN(4) {
	case 0:
		add(1+r.IntN(3), "warn", "client closed the connection early", func() map[string]any { return map[string]any{"ms": 200 + r.IntN(900)} })
	case 1:
		add(1+r.IntN(3), "warn", "request took longer than usual", func() map[string]any { return map[string]any{"ms": 400 + r.IntN(400)} })
	case 2:
		add(1, "error", "request failed", func() map[string]any { return map[string]any{"status": 500, "err": "invalid cursor"} })
	}
	return out
}
