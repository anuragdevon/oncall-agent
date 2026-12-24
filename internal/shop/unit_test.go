package shop

import (
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/incident"
)

func TestMain(m *testing.M) {
	MaybeRunService()
	runAsParent()
	os.Exit(m.Run())
}

func TestFormatAmount(t *testing.T) {
	for _, c := range []struct {
		version string
		cents   int
		want    string
	}{
		{"3.7.4", 124900, "1249.00"}, {"3.8.0", 124900, "1,249.00"}, {"3.8.0", 99905, "999.05"},
		{"3.10.0", 123456789, "1,234,567.89"},
	} {
		p := &payments{service: &service{spec: spec{Version: c.version}}}
		got := p.formatAmount(c.cents)
		if got != c.want {
			t.Errorf("%s formats %d as %q, want %q", c.version, c.cents, got, c.want)
		}
		if ok := plainAmount.MatchString(got); ok == strings.Contains(c.want, ",") {
			t.Errorf("provider accepts %q: %v", got, ok)
		}
	}
}

func TestToken(t *testing.T) {
	secret, exp := []byte("s"), time.Now().Add(time.Minute)
	tok := mintToken(secret, claims{"k1", exp})
	if _, err := checkToken(secret, tok, exp.Add(-time.Second)); err != nil {
		t.Errorf("valid token refused: %v", err)
	}
	if _, err := checkToken(secret, tok, exp); err == nil {
		t.Error("token accepted at its expiry")
	}
	if _, err := checkToken([]byte("other"), tok, time.Now()); err == nil {
		t.Error("token accepted with another secret")
	}
	if _, err := checkToken(secret, "junk", time.Now()); err == nil {
		t.Error("junk accepted")
	}
}

func TestGate(t *testing.T) {
	g := &gate{size: func() int { return 3 }}
	var running, peak atomic.Int64
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			if !g.acquire(100) {
				t.Error("refused below the queue limit")
				return
			}
			n := running.Add(1)
			for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
			}
			time.Sleep(time.Millisecond)
			running.Add(-1)
			g.release()
		})
	}
	wg.Wait()
	if p := peak.Load(); p != 3 {
		t.Errorf("peak = %d, want 3", p)
	}
	if in, q := g.stats(); in != 0 || q != 0 {
		t.Errorf("left %d in use and %d queued", in, q)
	}
	full := &gate{size: func() int { return 1 }}
	full.acquire(0)
	if full.acquire(0) {
		t.Error("accepted beyond a full queue")
	}
}

func TestCheckFix(t *testing.T) {
	s := &Stack{st: scenarioByID("inc-04").initialState(time.Now())}
	for _, c := range []struct {
		fix incident.Fix
		ok  bool
	}{
		{incident.Fix{Kind: incident.FixNone}, true},
		{incident.Fix{Kind: incident.FixRestart, Service: ordersName}, true},
		{incident.Fix{Kind: incident.FixRestart, Service: cardnetName}, false},
		{incident.Fix{Kind: incident.FixRestart, Service: "nope"}, false},
		{incident.Fix{Kind: incident.FixRollback, Service: paymentsName}, true},
		{incident.Fix{Kind: incident.FixRollback, Service: gatewayName}, false}, // no release on record
		{incident.Fix{Kind: incident.FixSetConfig, Service: ordersName, Key: "db_pool_size", Value: "20"}, true},
		{incident.Fix{Kind: incident.FixSetConfig, Service: ordersName, Key: "db_pool_size", Value: "lots"}, false},
		{incident.Fix{Kind: incident.FixSetConfig, Service: ordersName, Key: "db_pool_size", Value: "-1"}, false},
		{incident.Fix{Kind: incident.FixSetConfig, Service: ordersName, Key: "no_such_key", Value: "1"}, false},
		{incident.Fix{Kind: incident.FixSetConfig, Service: ordersName, Key: "stock_reconcile_enabled", Value: "off"}, false},
		{incident.Fix{Kind: "reboot", Service: ordersName}, false},
	} {
		if err := s.checkFix(c.fix); (err == nil) != c.ok {
			t.Errorf("checkFix(%+v) = %v", c.fix, err)
		}
	}
}

func TestStartErrors(t *testing.T) {
	if _, err := Start(t.Context(), StartOptions{Incident: "inc-99"}); err == nil {
		t.Error("unknown incident accepted")
	}
}
