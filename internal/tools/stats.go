package tools

import (
	"slices"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/incident"
)

func mean(pts []incident.Point) float64 {
	var sum float64
	for _, p := range pts {
		sum += p.V / float64(len(pts))
	}
	return sum
}

func minMax(pts []incident.Point) (lo, hi incident.Point) {
	lo, hi = pts[0], pts[0]
	for _, p := range pts[1:] {
		if p.V < lo.V {
			lo = p
		}
		if p.V > hi.V {
			hi = p
		}
	}
	return lo, hi
}

type shape int

const (
	flat    shape = iota // no single step or trend explains most of the variation
	step                 // one level, then another
	gradual              // a steady climb or fall
)

// change describes the single step or straight line that best explains a series.
type change struct {
	shape         shape
	at            time.Time // step: first point of the new level
	before, after float64   // step: mean levels; gradual: fitted ends
}

const (
	minSegment = 3   // a shorter run is a spike, which min and max already report
	explained  = 0.5 // share of the variance a step or line must account for
)

func findChange(pts []incident.Point) change {
	n := len(pts)
	if n < 2*minSegment {
		return change{}
	}
	m := mean(pts)
	var total, sxy, sxx float64
	mid := float64(n-1) / 2
	for i, p := range pts {
		total += (p.V - m) * (p.V - m)
		sxy += (float64(i) - mid) * (p.V - m)
		sxx += (float64(i) - mid) * (float64(i) - mid)
	}
	if total == 0 {
		return change{}
	}
	bestAt, best, left := 0, 0.0, 0.0
	for i := 1; i <= n-minSegment; i++ {
		left += pts[i-1].V - m
		if i < minSegment {
			continue
		}
		// Between-segment sum of squares, from the running sum of deviations.
		if gain := left * left * float64(n) / (float64(i) * float64(n-i)); gain > best {
			bestAt, best = i, gain
		}
	}
	slope := sxy / sxx
	line := slope * sxy
	if max(best, line) < explained*total {
		return change{}
	}
	if line >= best {
		return change{shape: gradual, before: m - slope*mid, after: m + slope*mid}
	}
	return change{shape: step, at: pts[bestAt].T, before: mean(pts[:bestAt]), after: mean(pts[bestAt:])}
}

// downsample averages runs of equal length, leaving at most n points. Each keeps its first time.
func downsample(pts []incident.Point, n int) []incident.Point {
	if len(pts) <= n {
		return pts
	}
	var out []incident.Point
	for run := range slices.Chunk(pts, (len(pts)+n-1)/n) {
		out = append(out, incident.Point{T: run[0].T, V: mean(run)})
	}
	return out
}
