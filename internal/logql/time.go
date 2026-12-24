package logql

import (
	"fmt"
	"time"
)

// TimeLayout is how evidence times are shown and may be typed back. Always UTC.
const TimeLayout = "01-02 15:04:05"

// Window is the period a snapshot covers.
type Window struct{ Start, End time.Time }

// ParseTime reads a full timestamp, "12-24 14:03:05" or just "14:03:05". Missing parts are
// filled in so that the result lands in the window, or as near to it as possible.
func (w Window) ParseTime(s string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	start, end := w.Start.UTC(), w.End.UTC()
	for _, layout := range []string{TimeLayout, "01-02 15:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			return w.nearest(t.AddDate(start.Year(), 0, 0), t.AddDate(end.Year(), 0, 0)), nil
		}
	}
	for _, layout := range []string{"15:04:05Z07:00", "15:04:05", "15:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			t = t.UTC()
			on := func(day time.Time) time.Time {
				return time.Date(day.Year(), day.Month(), day.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
			}
			return w.nearest(on(start), on(end), on(start.AddDate(0, 0, -1)), on(end.AddDate(0, 0, 1))), nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a time; write it like %q or %q (UTC)",
		clip(s, 40), start.Format(TimeLayout), start.Format("15:04:05"))
}

func (w Window) nearest(candidates ...time.Time) time.Time {
	distance := func(t time.Time) time.Duration {
		return max(w.Start.Sub(t), t.Sub(w.End), 0)
	}
	best := candidates[0]
	for _, c := range candidates[1:] {
		if distance(c) < distance(best) {
			best = c
		}
	}
	return best
}

// CompareTime orders t against ref. Unless ref has a fraction, t is cut to whole seconds, so a
// line displayed as 14:03:05 equals 14:03:05 whatever its milliseconds.
func CompareTime(t, ref time.Time) int {
	if ref.Nanosecond() == 0 {
		t = t.Truncate(time.Second)
	}
	return t.Compare(ref)
}
