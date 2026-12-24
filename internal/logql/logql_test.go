package logql

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/incident"
)

var (
	start  = time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	window = Window{Start: start, End: start.Add(30 * time.Minute)}
)

func line() *incident.LogLine {
	return &incident.LogLine{
		ID: "L42", Time: start.Add(5*time.Minute + 700*time.Millisecond),
		Service: "payments", Level: "error", Msg: `Charge "failed": Timeout at café`,
		Fields: map[string]any{
			"status": 503.0, "ratio": 1234567.5, "code": "007", "took": "250ms", "attempt": 3,
			"ok": false, "none": nil, "exp": "1e3", "path": `C:\dir`,
			"http":  map[string]any{"status": 500.0, "req": map[string]any{"method": "POST"}},
			"a.b":   map[string]any{"c": "deep"},
			"tags":  []any{"x", "y"},
			"since": "odd",
			"until": "2026-12-24T14:00:00.5Z",
		},
	}
}

func TestMatch(t *testing.T) {
	t.Parallel()
	for q, want := range map[string]bool{
		"":                            true,
		"   ":                         true,
		"level = error":               true,
		"LEVEL=ERROR":                 true,
		"level == error":              true,
		"id = L42":                    true,
		"service != payments":         false,
		"service = shop":              false,
		`msg contains "timeout"`:      true,
		`message CONTAINS timeout`:    true,
		`msg NOT CONTAINS "timeout"`:  false,
		"status >= 500":               true,
		"status < 500":                false,
		"attempt = 3 AND attempt < 4": true,
		"level IN (warn, error)":      true,
		"level NOT IN (warn, error)":  false,
		"http.status = 500":           true,
		"http.req.method = post":      true,
		"http.req.nope = post":        false,
		"ok = false":                  true,
		"tags CONTAINS x":             true,
		"EXISTS status":               true,
		"EXISTS nope":                 false,
		"EXISTS none":                 false,
		"NOT EXISTS nope":             true,
		`"since" = odd`:               true,
		// AND binds tighter than OR.
		"level = error OR level = info AND service = shop":   true,
		"(level = error OR level = info) AND service = shop": false,
		"NOT level = info AND service = payments":            true,
		// Times.
		"time >= 14:05:00":                           true,
		"time = 14:05:00":                            true,
		"time <= 14:05":                              true,
		"time > 14:05:00":                            false,
		`time > "12-24 14:04:59"`:                    true,
		`time < "2026-12-24T14:05:00.5Z"`:            false,
		`ts >= 2026-12-24T14:06:00Z`:                 false,
		`until > 2026-12-24T14:00:00Z`:               true,
		"service = payments and not (status = 200)":  true,
		`msg = "charge \"FAILED\": timeout at café"`: true,
	} {
		check(t, q, want)
	}
}

// Each group covers a bug in the original logq, checked against that code.
func TestLogqBugs(t *testing.T) {
	t.Parallel()
	for name, cases := range map[string]map[string]bool{
		"since units":          {"time SINCE 30m AGO": true, "time SINCE 10m AGO": false, "time SINCE 2d AGO": true, "time SINCE 1h30m AGO": true},
		"since bare minutes":   {"time SINCE 25 AGO": true, "time SINCE 24.5 AGO": false},
		"escapes":              {`msg CONTAINS "\"failed\""`: true, `path = "C:\\dir"`: true, `path = "C:\dir"`: true},
		"non-ascii":            {"msg CONTAINS café": true},
		"double not":           {"NOT NOT level = error": true},
		"not equal missing":    {"nope != 1": true, "nope NOT IN (1)": true, "nope NOT CONTAINS 1": true, "nope = 1": false},
		"in is numeric":        {"status = 503.0": true, "status IN (503.0)": true},
		"text is not numeric":  {"code = 7": false, "code = 007": true, "exp = 1000": false},
		"number against text":  {"status > 100ms": false, "status < abc": false, "status > abc": false, "took > 100ms": true, "took > 1s": false},
		"level severity":       {"level >= warn": true, "level < warn": false, "level = err": true, "level > bogus": false},
		"plain large decimals": {"ratio CONTAINS 1234567.5": true},
		"dotted key":           {"a.b.c = deep": true},
	} {
		t.Run(name, func(t *testing.T) {
			for q, want := range cases {
				check(t, q, want)
			}
		})
	}
}

func check(t *testing.T, q string, want bool) {
	t.Helper()
	got, err := Parse(q, window)
	if err != nil {
		t.Errorf("Parse(%q): %v", q, err)
		return
	}
	if got.Match(line()) != want {
		t.Errorf("Match(%q) = %v, want %v", q, !want, want)
	}
}

func TestSyntaxErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		q, want string
		pos     int
	}{
		{"level =", "expected a value after =, found the end", 7},
		{"level", `write msg CONTAINS "level"`, 0},
		{`status = 1 AND "timed out"`, `write msg CONTAINS "timed out"`, 15},
		{"level error", "expected an operator", 6},
		{`msg LIKE "%x%"`, `found "LIKE"`, 4},
		{"msg ~ x", `found "~"`, 4},
		{"level = error service = shop", "expected AND, OR", 14},
		{`msg CONTAINS "abc`, "never closed", 13},
		{`msg CONTAINS "abc\`, "never closed", 13},
		{"(level = error", `to close the "(" at character 1`, 14},
		{"level = error)", "expected AND, OR", 13},
		{"level IN ()", "expected a value", 10},
		{"level IN (a b)", `expected "," or ")"`, 12},
		{"level IN a", "bracketed list", 9},
		{"level NOT = a", "expected IN or CONTAINS after NOT", 10},
		{"state = in", "keyword", 8},
		{"!level = a", "use NOT", 0},
		{"= a", "expected a field name", 0},
		{"time > yesterday", "is not a time", 7},
		{"time SINCE soon AGO", "expected a duration", 11},
		{"time SINCE -5m AGO", "expected a duration", 11},
		{"time SINCE 1e300 AGO", "expected a duration", 11},
		{"time SINCE 5m", "expected AGO", 13},
		{"status SINCE 5m AGO", "only works on time", 7},
		{strings.Repeat("(", 60) + "a=1" + strings.Repeat(")", 60), "levels deep", 51},
		{strings.Repeat("NOT ", 60) + "a=1", "levels deep", 204},
		{strings.Repeat("x", maxLength+1), "longer than", maxLength},
	} {
		_, err := Parse(tc.q, window)
		var se *SyntaxError
		if !errors.As(err, &se) {
			t.Errorf("Parse(%q) = %v, want a SyntaxError", tc.q, err)
			continue
		}
		if !strings.Contains(se.Error(), tc.want) || !strings.Contains(se.Error(), Example) || se.Pos != tc.pos {
			t.Errorf("Parse(%q) at %d: %v\nwant %q at %d", tc.q, se.Pos, se, tc.want, tc.pos)
		}
		if len(se.Error()) > 300 {
			t.Errorf("Parse(%q): error is %d bytes", tc.q, len(se.Error()))
		}
	}
	if _, err := Parse(Example, window); err != nil {
		t.Errorf("the advertised example is invalid: %v", err)
	}
}

func TestParseTime(t *testing.T) {
	t.Parallel()
	midnight := Window{Start: time.Date(2026, 12, 31, 23, 50, 0, 0, time.UTC), End: time.Date(2027, 1, 1, 0, 20, 0, 0, time.UTC)}
	for _, tc := range []struct {
		w       Window
		in, out string
	}{
		{window, "14:03:05", "2026-12-24T14:03:05Z"},
		{window, "14:03:05.25", "2026-12-24T14:03:05.25Z"},
		{window, "14:03", "2026-12-24T14:03:00Z"},
		{window, "12-23 09:00:00", "2026-12-23T09:00:00Z"},
		{window, "2026-12-24T19:33:05+05:30", "2026-12-24T14:03:05Z"},
		{midnight, "23:55", "2026-12-31T23:55:00Z"},
		{midnight, "00:05:00", "2027-01-01T00:05:00Z"},
		{midnight, "01-01 00:05:00", "2027-01-01T00:05:00Z"},
		{midnight, "12-31 23:55:00", "2026-12-31T23:55:00Z"},
	} {
		got, err := tc.w.ParseTime(tc.in)
		if err != nil || got.Format(time.RFC3339Nano) != tc.out {
			t.Errorf("ParseTime(%q) = %v, %v; want %s", tc.in, got, err, tc.out)
		}
	}
}

func TestFields(t *testing.T) {
	t.Parallel()
	q, err := Parse("a = 1 AND (b.c > 2 OR EXISTS a)", window)
	if err != nil || strings.Join(q.Fields(), " ") != "a b.c" {
		t.Errorf("Fields = %v, %v", q.Fields(), err)
	}
}

// FuzzParse checks that nothing panics and that String is a faithful, stable rendering.
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		Example, "NOT NOT (a IN (1, 'b') OR x.y != \"q\\\"\")", "time SINCE 30m AGO", "time >= 14:03:05.5",
		"a NOT CONTAINS \\", "((((", "\"\" = ''", "é=\xff", "EXISTS \"in\"", "status >= 1e999", "time SINCE 9e99d AGO",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		q, err := Parse(in, window)
		if err != nil {
			return
		}
		matched, text := q.Match(line()), q.String()
		if len(text) > maxLength || strings.Count(text, "(")+strings.Count(text, "NOT") > maxDepth {
			return // the explicit brackets String adds can exceed the limits
		}
		again, err := Parse(text, window)
		if err != nil {
			t.Fatalf("%q rendered as %q, which fails: %v", in, text, err)
		}
		if again.String() != text || again.Match(line()) != matched {
			t.Fatalf("%q rendered as %q, which reads back as %q", in, text, again)
		}
	})
}
