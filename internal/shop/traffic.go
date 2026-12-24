package shop

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"
)

// load describes the customers. Arrivals do not slow down when the shop does.
type load struct {
	rps            float64
	browse         int // out of 100; the rest is split by the next two, then checkouts
	history        int
	cancel         int
	cancelShipped  int // out of 100 requests, tries to cancel an order that has already shipped
	fullReceiptPct int
	saleReferrer   int // out of 100 visits, from the sale page
	maxItems       int
}

var normalLoad = load{rps: 26, browse: 42, history: 14, cancel: 2, saleReferrer: 4, maxItems: 3}

func (s *Stack) setLoad(l load) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.load = l
}

func (s *Stack) generate() {
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 256}}
	slots := make(chan struct{}, 600)
	for {
		s.mu.Lock()
		l := s.load
		s.mu.Unlock()
		if !s.sleep(time.Duration(rand.ExpFloat64() / l.rps * float64(time.Second))) {
			return
		}
		select {
		case slots <- struct{}{}:
			s.goRun(func() {
				defer func() { <-slots }()
				s.visit(client, l)
			})
		default:
		}
	}
}

func (s *Stack) visit(client *http.Client, l load) {
	req := fmt.Sprintf("%08x", rand.Uint32())
	customer := 1 + rand.IntN(1000)
	method, path := "GET", ""
	var body any
	switch n := rand.IntN(100); {
	case n < l.cancelShipped:
		// Every third order in the shop's history has shipped.
		method, path = "POST", fmt.Sprintf("/orders/%d/cancel", 3*(1+rand.IntN(3000)))
	case n < l.cancelShipped+l.browse:
		path = "/products/" + skuName(rand.IntN(skuCount))
	case n < l.cancelShipped+l.browse+l.history:
		path = fmt.Sprintf("/customers/%d/orders", customer)
	case n < l.cancelShipped+l.browse+l.history+l.cancel:
		method, path = "POST", fmt.Sprintf("/orders/%d/cancel", 1+3*rand.IntN(3000))
	default:
		method, path = "POST", "/checkout"
		c := checkout{Customer: customer, Qty: 1 + rand.IntN(3), ClientVersion: "5.2"}
		for range 1 + rand.IntN(l.maxItems) {
			c.SKUs = append(c.SKUs, skuName(rand.IntN(skuCount)))
		}
		if rand.IntN(100) < l.fullReceiptPct {
			c.Receipt = "full"
		}
		if rand.IntN(100) < 4 {
			c.ClientVersion, c.Promo = "4.1", "WELCOME5"
		}
		body = c
	}
	var in io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		in = bytes.NewReader(b)
	}
	hr, err := http.NewRequestWithContext(s.ctx, method, s.urls[gatewayName]+path, in)
	if err != nil {
		return
	}
	referrer := []string{"direct", "search", "/home", "/new-in", "newsletter"}[rand.IntN(5)]
	if rand.IntN(100) < l.saleReferrer {
		referrer = "/sale/winter-weekend"
	}
	hr.Header.Set("X-Request-Id", req)
	hr.Header.Set("X-Client", fmt.Sprintf("10.%d.%d.%d", rand.IntN(250), rand.IntN(250), 1+rand.IntN(250)))
	hr.Header.Set("X-Referrer", strings.TrimSpace(referrer))
	resp, err := client.Do(hr)
	if err != nil {
		return
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
}
