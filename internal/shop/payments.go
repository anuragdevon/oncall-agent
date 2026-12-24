package shop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// groupedAmountsFrom is the payments release that switched to the shared money formatter.
const groupedAmountsFrom = "3.8.0"

const tokenFile = "cardnet-token"

type charge struct {
	Order    string `json:"order"`
	Customer int    `json:"customer"`
	Cents    int    `json:"cents"`
	Receipt  string `json:"receipt,omitempty"` // "full" asks for the itemised receipt
}

type payments struct {
	*service
	pool         gate // slots for calls to the card provider
	providerMs   window
	providerErrs window
	token        string

	mu       sync.Mutex
	receipts map[string][]byte
}

func newPayments(s *service) error {
	p := &payments{service: s, receipts: map[string][]byte{}}
	p.pool.size = func() int { return s.num("cardnet_pool_size") }
	b, err := os.ReadFile(filepath.Join(s.Dir, tokenFile))
	if err != nil {
		return err
	}
	p.token = string(b)
	loaded, err := readClaims(p.token)
	if err != nil {
		return err
	}
	s.log.info("cardnet token loaded", "kid", loaded.KeyID, "not_after", loaded.Expires.Format(time.RFC3339))
	go p.watchToken(loaded)
	go p.enforceMemoryLimit()

	s.gauge("cardnet_pool_in_use", "connections", func() float64 { n, _ := p.pool.stats(); return float64(n) })
	s.gauge("cardnet_pool_size", "connections", func() float64 { return float64(p.pool.size()) })
	s.gauge("queue_depth", "requests", func() float64 { _, n := p.pool.stats(); return float64(n) })
	s.percentile("cardnet_latency_p50_ms", &p.providerMs, .5)
	s.percentile("cardnet_latency_p99_ms", &p.providerMs, .99)
	s.gauge("cardnet_error_rate_pct", "percent", func() float64 {
		return 100 * float64(p.providerErrs.count()) / float64(max(1, p.providerMs.count()))
	})
	s.handle("POST /charges", p.charge)
	return nil
}

func (p *payments) charge(r *http.Request) (int, any) {
	req := reqID(r)
	var c charge
	if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
		return 400, map[string]string{"error": "bad request"}
	}
	if !p.pool.acquire(p.num("max_queue")) {
		if p.sampled(req) {
			_, queued := p.pool.stats()
			p.log.warn("charge refused, queue is full", "req", req, "queued", queued)
		}
		return 503, map[string]string{"error": "too many charges in progress"}
	}
	defer p.pool.release()

	// A charge that has been accepted is carried through even if the caller hangs up.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), p.millis("cardnet_timeout_ms"))
	defer cancel()
	amount := p.formatAmount(c.Cents)
	start := time.Now()
	err := p.call(ctx, "POST", p.Upstreams[cardnetName]+"/v2/charges", req,
		map[string]string{"amount": amount, "currency": "EUR", "reference": c.Order}, nil,
		"Authorization", "Bearer "+p.token)
	took := ms(time.Since(start))
	p.providerMs.add(took)

	var ue *upstreamError
	switch {
	case err == nil:
	case errors.As(err, &ue) && ue.status == 402:
		p.log.warn("card declined", "req", req, "order", c.Order, "ms", took)
		return 402, map[string]string{"error": "card declined"}
	default:
		p.providerErrs.add(1)
		kv := []any{"req", req, "amount", amount, "ms", took}
		if ue != nil {
			kv = append(kv, "status", ue.status, "body", ue.body)
		} else {
			kv = append(kv, "err", err)
		}
		p.log.error("cardnet request failed", kv...)
		return 502, map[string]string{"error": "charge not completed"}
	}
	if c.Receipt == "full" {
		p.keepReceipt(c, amount)
	}
	if p.sampled(req) {
		p.log.info("charge captured", "req", req, "order", c.Order, "amount", amount, "ms", took)
	}
	return 201, map[string]string{"status": "captured"}
}

func (p *payments) formatAmount(cents int) string {
	if !atLeast(p.Version, groupedAmountsFrom) {
		return fmt.Sprintf("%d.%02d", cents/100, cents%100)
	}
	// The formatter was written for invoices, so it groups thousands: "1,249.00".
	whole := strconv.Itoa(cents / 100)
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	return fmt.Sprintf("%s.%02d", whole, cents%100)
}

// keepReceipt renders an itemised receipt for later download. Nothing ever removes one,
// so memory grows for as long as customers ask for them.
func (p *payments) keepReceipt(c charge, amount string) {
	line := fmt.Sprintf("<tr><td>%s</td><td>%d</td><td>%s</td></tr>\n", c.Order, c.Customer, amount)
	page := []byte(strings.Repeat(line, 500_000/len(line)))
	p.mu.Lock()
	defer p.mu.Unlock()
	p.receipts[c.Order] = page
}

// enforceMemoryLimit ends the process the way a container runtime would: at once, without a word.
func (p *payments) enforceMemoryLimit() {
	for range time.Tick(200 * time.Millisecond) {
		if limit := p.num("memory_limit_mb"); limit > 0 && memoryMB() > float64(limit) {
			os.Exit(137)
		}
	}
}

// watchToken notices when the token on disk is rotated. The one in use is only read at startup.
func (p *payments) watchToken(loaded claims) {
	last := loaded.KeyID
	for range time.Tick(time.Second) {
		b, err := os.ReadFile(filepath.Join(p.Dir, tokenFile))
		if err != nil {
			continue
		}
		c, err := readClaims(string(b))
		if err != nil || c.KeyID == last {
			continue
		}
		last = c.KeyID
		p.log.info("cardnet token file changed on disk", "kid", c.KeyID, "not_after", c.Expires.Format(time.RFC3339),
			"active_kid", loaded.KeyID, "active_not_after", loaded.Expires.Format(time.RFC3339))
	}
}

// atLeast compares dotted versions.
func atLeast(v, floor string) bool {
	a, b := strings.Split(v, "."), strings.Split(floor, ".")
	for i := range b {
		var x int
		if i < len(a) {
			x, _ = strconv.Atoi(a[i])
		}
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y
		}
	}
	return true
}
