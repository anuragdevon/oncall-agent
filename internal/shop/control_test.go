package shop

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/incident"
)

// idleStack has state but no processes: enough for the API and for a fix of kind "none".
func idleStack(t *testing.T) *Stack {
	st := &Stack{
		opt: StartOptions{DataDir: t.TempDir()}, sc: scenarioByID("inc-10"), series: map[string]*incident.Series{},
	}
	st.st = st.sc.initialState(time.Now())
	return st
}

func TestControlRefusals(t *testing.T) {
	st := idleStack(t)
	srv := httptest.NewServer(st.Handler())
	defer srv.Close()
	port := srv.URL[strings.LastIndex(srv.URL, ":"):]
	const fix = `{"key":"k","fix":{"kind":"none"}}`
	for _, c := range []struct {
		name, method, path, body string
		host                     string
		header                   map[string]string
		want                     int
	}{
		{"rebound name", "POST", "/fix", fix, "evil.example" + port, nil, 403},
		{"rebound name, read", "GET", "/snapshot", "", "evil.example" + port, nil, 403},
		{"another port", "POST", "/fix", fix, "127.0.0.1:1", nil, 403},
		{"no port", "POST", "/fix", fix, "127.0.0.1", nil, 403},
		{"cross-site fetch", "POST", "/fix", fix, "", map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		{"same-site fetch", "POST", "/fix", fix, "", map[string]string{"Sec-Fetch-Site": "same-site"}, 403},
		{"foreign origin", "POST", "/fix", fix, "", map[string]string{"Origin": "https://evil.example"}, 403},
		{"opaque origin", "POST", "/fix", fix, "", map[string]string{"Origin": "null"}, 403},
		{"form", "POST", "/fix", fix, "", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, 415},
		{"plain text", "POST", "/fix", fix, "", map[string]string{"Content-Type": "text/plain"}, 415},
		{"no type", "POST", "/fix", fix, "", map[string]string{"Content-Type": ""}, 415},
		{"oversized", "POST", "/fix", strings.Repeat(" ", maxFixBody) + fix, "", nil, 413},
		{"trailing junk", "POST", "/fix", fix + "x", "", nil, 400},
		{"wrong method", "GET", "/fix", "", "", nil, 405},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, err := http.NewRequest(c.method, srv.URL+c.path, strings.NewReader(c.body))
			if err != nil {
				t.Fatal(err)
			}
			r.Header.Set("Content-Type", "application/json")
			for k, v := range c.header {
				r.Header.Set(k, v)
			}
			if c.host != "" {
				r.Host = c.host
			}
			resp, err := http.DefaultClient.Do(r)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != c.want {
				t.Errorf("status %d, want %d", resp.StatusCode, c.want)
			}
			if ok, _ := st.Applied(t.Context(), "k"); ok {
				t.Fatal("the fix went through")
			}
		})
	}

	c := Dial(srv.URL)
	plan, err := c.Plan(t.Context(), incident.Fix{Kind: incident.FixNone})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Apply(t.Context(), "k", incident.Fix{Kind: incident.FixNone}, plan); err != nil {
		t.Errorf("the real client was refused: %v", err)
	}
	if ok, err := c.Applied(t.Context(), "k"); !ok || err != nil {
		t.Errorf("Applied = %v, %v", ok, err)
	}
}

// A fix that began but never finished may have changed something, so "no" would be a guess.
func TestAHalfDoneFixIsNotReportedAsNotRun(t *testing.T) {
	st := &Stack{st: state{Applied: map[string]*appliedFix{"half": {}, "done": {Done: true}}}}
	if ok, err := st.Applied(t.Context(), "half"); ok || err == nil {
		t.Errorf("half done: %v, %v", ok, err)
	}
	if ok, err := st.Applied(t.Context(), "done"); !ok || err != nil {
		t.Errorf("done: %v, %v", ok, err)
	}
	if ok, err := st.Applied(t.Context(), "never"); ok || err != nil {
		t.Errorf("never sent: %v, %v", ok, err)
	}
}

func TestListenLoopback(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:0", ":0", "[::]:0", "192.168.1.10:0", "example.com:0", "localhost:0", "127.0.0.1"} {
		if ln, err := ListenLoopback(addr); err == nil {
			ln.Close()
			t.Errorf("%s accepted", addr)
		}
	}
	ln, err := ListenLoopback("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
}

func TestTruthFor(t *testing.T) {
	t.Parallel()
	snap, err := incident.Load(filepath.Join(root, "incidents", "inc-10"))
	if err != nil {
		t.Fatal(err)
	}
	want, err := TruthFor("inc-10", snap)
	if err != nil {
		t.Fatal(err)
	}
	// A live run's snapshot may include its own fix, which is not evidence of the cause.
	snap.Config.Changes = append(snap.Config.Changes, incident.ConfigChange{
		ID: "C99", Service: paymentsName, Key: "cardnet_timeout_ms", Old: "80", New: "800", Author: fixAuthor})
	if got, err := TruthFor("inc-10", snap); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the agent's own change altered the truth: %v", err)
	}
	if _, err := TruthFor("inc-11", snap); err == nil {
		t.Error("accepted a snapshot of another incident")
	}
	if _, err := TruthFor("inc-99", snap); err == nil {
		t.Error("accepted an unknown incident")
	}
	snap.Logs = nil
	snap.Config.Changes = nil
	if _, err := TruthFor("inc-10", snap); err == nil {
		t.Error("accepted a snapshot without the evidence")
	}
}
