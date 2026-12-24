package shop

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
)

type entry struct {
	Value   json.RawMessage `json:"value"`
	Expires time.Time       `json:"expires"`
}

// newCache is a small key-value store. Like Redis it runs every command on one loop, and it saves
// itself to disk from that same loop, so a write that never returns stops everything.
func newCache(s *service) error {
	var (
		data      = map[string]entry{}
		commands  = make(chan func())
		pending   atomic.Int64
		busySince atomic.Int64 // unix ms, 0 when idle
		entries   atomic.Int64
		hits      window
	)
	// The path is per process, so a replacement never meets its predecessor's file.
	path := filepath.Join(s.Dir, snapshotFile(os.Getpid()))
	save := func() error {
		start := time.Now()
		b, err := json.Marshal(data)
		if err != nil {
			return err
		}
		s.log.info("snapshot started", "entries", len(data))
		if err := os.WriteFile(path, b, 0o644); err != nil {
			return err
		}
		s.log.info("snapshot saved", "bytes", len(b), "ms", ms(time.Since(start)))
		return nil
	}
	go func() {
		next := time.NewTicker(max(time.Second, time.Duration(s.num("snapshot_interval_s"))*time.Second))
		for {
			select {
			case cmd := <-commands:
				cmd()
			case <-next.C:
				busySince.Store(time.Now().UnixMilli())
				if err := save(); err != nil {
					s.log.warn("snapshot failed", "err", err)
				}
				busySince.Store(0)
			}
		}
	}()
	go func() {
		for range time.Tick(5 * time.Second) {
			if at := busySince.Load(); at > 0 && time.Since(time.UnixMilli(at)) > 2*time.Second {
				s.log.warn("command loop has not run", "for_ms", time.Since(time.UnixMilli(at)).Milliseconds(),
					"pending", pending.Load())
			}
		}
	}()

	// do runs f on the loop, or gives up when the caller does.
	do := func(r *http.Request, f func()) bool {
		pending.Add(1)
		defer pending.Add(-1)
		done := make(chan struct{})
		select {
		case commands <- func() { f(); close(done) }:
			<-done
			return true
		case <-r.Context().Done():
			return false
		}
	}
	gone := map[string]string{"error": "timed out"}

	s.handle("GET /entries/{key}", func(r *http.Request) (int, any) {
		var e entry
		var ok bool
		if !do(r, func() { e, ok = data[r.PathValue("key")] }) {
			return 503, gone
		}
		if !ok || time.Now().After(e.Expires) {
			hits.add(0)
			return 404, nil
		}
		hits.add(100)
		return 200, e.Value
	})
	s.handle("PUT /entries/{key}", func(r *http.Request) (int, any) {
		var v json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
			return 400, nil
		}
		ok := do(r, func() {
			if len(data) >= s.num("max_entries") {
				for k := range data {
					delete(data, k)
					break
				}
			}
			data[r.PathValue("key")] = entry{v, time.Now().Add(time.Duration(s.num("ttl_s")) * time.Second)}
			entries.Store(int64(len(data)))
		})
		if !ok {
			return 503, gone
		}
		return 204, nil
	})
	s.gauges = append(s.gauges, gauge{"hit_rate_pct", "percent", hits.mean})
	s.gauge("entries", "entries", func() float64 { return float64(entries.Load()) })
	s.gauge("pending_commands", "commands", func() float64 { return float64(pending.Load()) })
	return nil
}

func snapshotFile(pid int) string { return fmt.Sprintf("cache-%d.snapshot", pid) }
