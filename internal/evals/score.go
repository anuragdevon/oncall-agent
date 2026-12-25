// Package evals measures the agent against known incidents. Scoring is plain code: no model
// marks another model's work.
package evals

import (
	"math"
	"slices"
	"strings"

	"github.com/anuragdevon/oncall-agent/internal/agentapi"
	"github.com/anuragdevon/oncall-agent/internal/incident"
	"github.com/anuragdevon/oncall-agent/internal/replay"
)

// Grade compares a report with the truth. seen holds every evidence ID shown to the system
// during the run. A nil report scores zero.
func Grade(r *agentapi.Report, t incident.Truth, seen map[string]bool) replay.Score {
	if r == nil {
		return replay.Score{}
	}
	s := replay.Score{
		Service:  sameService(r.Service, t.Service, t.Cause),
		Cause:    r.Cause == t.Cause,
		Evidence: evidenceHolds(r.Evidence, t.Evidence, seen),
		Fix:      fixMatches(r.Fix, t),
	}
	s.Solved = s.Service && s.Cause && s.Evidence
	return s
}

// A false alarm has no faulty service, so any service (or none) is right once the cause is.
func sameService(got, want string, cause incident.Cause) bool {
	return cause == "no_fault" || strings.EqualFold(strings.TrimSpace(got), want)
}

// evidenceHolds fails on a single unseen citation: an invented ID is worse than a missing one.
func evidenceHolds(cites []agentapi.Citation, groups [][]string, seen map[string]bool) bool {
	cited := make(map[string]bool, len(cites))
	for _, c := range cites {
		if !seen[c.ID] {
			return false
		}
		cited[c.ID] = true
	}
	if len(cited) == 0 {
		return false
	}
	for _, g := range groups {
		hit := false
		for _, id := range g {
			if cited[id] {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	return true
}

func fixMatches(got incident.Fix, t incident.Truth) bool {
	return sameFix(got, t.Fix) || slices.ContainsFunc(t.AlsoFixes, func(f incident.Fix) bool { return sameFix(got, f) })
}

func sameFix(got, want incident.Fix) bool {
	if got.Kind != want.Kind {
		return false
	}
	switch want.Kind {
	case incident.FixNone:
		return true
	case incident.FixSetConfig:
		return strings.EqualFold(got.Service, want.Service) && got.Key == want.Key &&
			(want.Value == "" || got.Value == want.Value)
	default:
		return strings.EqualFold(got.Service, want.Service)
	}
}

// Wilson returns the 95% interval for k successes in n runs. With so few runs, a bare
// percentage would overstate how much we know.
func Wilson(k, n int) (lo, hi float64) {
	if n == 0 {
		return 0, 1
	}
	const z = 1.96
	p, nf := float64(k)/float64(n), float64(n)
	d := 1 + z*z/nf
	mid := (p + z*z/(2*nf)) / d
	half := z * math.Sqrt(p*(1-p)/nf+z*z/(4*nf*nf)) / d
	return math.Max(0, mid-half), math.Min(1, mid+half)
}
