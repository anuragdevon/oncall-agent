package shop

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"time"
)

const (
	gatewayName  = "gateway"
	ordersName   = "orders"
	cacheName    = "catalog-cache"
	paymentsName = "payments"
	cardnetName  = "cardnet"
)

// newGateway is the public edge. It admits at most max_in_flight requests and rejects the rest,
// which protects everything behind it.
func newGateway(s *service) error {
	var admitted, rejectedTick atomic.Int64
	var rejected window
	s.gauge("in_flight_limit", "requests", func() float64 { return float64(s.num("max_in_flight")) })
	s.gauge("rejected_rps", "rps", func() float64 { return s.perSecond(float64(rejected.count())) })

	go func() { // one line a second, however many were turned away
		for range time.Tick(time.Second) {
			if n := rejectedTick.Swap(0); n > 0 {
				s.log.warn("requests rejected at admission", "count", n, "in_flight", admitted.Load(),
					"limit", s.num("max_in_flight"), "status", 503)
			}
		}
	}()

	forward := func(r *http.Request) (int, any) {
		start := time.Now()
		if admitted.Add(1) > int64(s.num("max_in_flight")) {
			admitted.Add(-1)
			rejected.add(1)
			rejectedTick.Add(1)
			return http.StatusServiceUnavailable, map[string]string{"error": "busy, try again"}
		}
		defer admitted.Add(-1)
		ctx, cancel := context.WithTimeout(r.Context(), s.millis("orders_timeout_ms"))
		defer cancel()
		var in, out any
		if r.Method == http.MethodPost {
			in = readAny(r)
		}
		err := s.call(ctx, r.Method, s.Upstreams[ordersName]+r.URL.Path, reqID(r), in, &out)
		status := http.StatusOK
		if err != nil {
			status = http.StatusBadGateway
			var ue *upstreamError
			if errors.As(err, &ue) {
				status = ue.status
			} else if errors.Is(err, context.DeadlineExceeded) {
				status = http.StatusGatewayTimeout
			}
		}
		took := ms(time.Since(start))
		common := []any{"req", reqID(r), "method", r.Method, "path", r.URL.Path, "status", status, "ms", took}
		if status >= 500 {
			s.log.error("request failed", append(common, "upstream", ordersName, "err", err)...)
			return status, map[string]string{"error": "something went wrong"}
		}
		if s.sampled(reqID(r)) {
			s.log.info("request", append(common, "client", r.Header.Get("X-Client"), "referrer", r.Header.Get("X-Referrer"))...)
		}
		return status, out
	}
	s.handle("GET /products/{sku}", forward)
	s.handle("GET /customers/{id}/orders", forward)
	s.handle("POST /checkout", forward)
	s.handle("POST /orders/{id}/cancel", forward)
	return nil
}
