//go:build race

package shop

// The race detector slows the full table scans of inc-09 about tenfold, so fewer rows do.
func init() { scenarioByID("inc-09").orders = 25000 }
