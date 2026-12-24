package shop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// childEnv carries the spec of a service process. Its presence turns the binary into that service.
const childEnv = "ONCALL_SHOP_CHILD"

// metricWindow is the rolling window behind every rate and percentile.
const metricWindow = 4 * time.Second

type spec struct {
	Name      string            `json:"name"`
	Version   string            `json:"version"`
	Dir       string            `json:"dir"`
	Config    map[string]string `json:"config"`
	Upstreams map[string]string `json:"upstreams"` // name -> base URL
}

// MaybeRunService must be the first call in main (or TestMain) of any binary that calls Start:
// the stack re-executes that binary once per service. In a normal run it returns at once.
func MaybeRunService() {
	raw := os.Getenv(childEnv)
	if raw == "" {
		return
	}
	var sp spec
	if err := json.Unmarshal([]byte(raw), &sp); err != nil {
		fmt.Fprintln(os.Stderr, "bad service spec:", err)
		os.Exit(2)
	}
	if err := runService(sp); err != nil {
		fmt.Fprintln(os.Stderr, sp.Name+":", err)
		os.Exit(1)
	}
	os.Exit(0)
}

type service struct {
	spec
	log     *logger
	mux     *http.ServeMux
	admin   *http.ServeMux
	client  *http.Client
	started time.Time

	cfgMu sync.RWMutex
	cfg   map[string]string

	latency  window // every finished request, in ms
	failures window // those that ended in a 5xx
	inFlight atomic.Int64
	gauges   []gauge
}

type gauge struct {
	name, unit string
	read       func() (float64, bool)
}

type reading struct {
	Name  string  `json:"name"`
	Unit  string  `json:"unit"`
	Value float64 `json:"value"`
}

// runService serves until the supervisor asks it to drain or goes away.
// File descriptor 3 is the listening socket, 4 the pipe that reports the admin address.
func runService(sp spec) error {
	debug.SetGCPercent(40)
	runtime.GOMAXPROCS(4)
	s := &service{
		spec: sp, log: &logger{out: os.Stdout}, mux: http.NewServeMux(), admin: http.NewServeMux(),
		started: time.Now(), cfg: sp.Config,
		client: &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 128, IdleConnTimeout: 30 * time.Second}},
	}
	build, ok := map[string]func(*service) error{
		gatewayName: newGateway, ordersName: newOrders, cacheName: newCache,
		paymentsName: newPayments, cardnetName: newCardnet,
	}[sp.Name]
	if !ok {
		return fmt.Errorf("unknown service %q", sp.Name)
	}
	if err := build(s); err != nil {
		return err
	}
	ln, err := net.FileListener(os.NewFile(3, "listener"))
	if err != nil {
		return err
	}
	adminLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	drain := make(chan struct{})
	var once sync.Once
	s.admin.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) { writeBody(w, 200, s.read()) })
	s.admin.HandleFunc("POST /config", s.reload)
	s.admin.HandleFunc("POST /drain", func(http.ResponseWriter, *http.Request) { once.Do(func() { close(drain) }) })
	go http.Serve(adminLn, s.admin)

	srv := &http.Server{Handler: s.mux}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()
	s.log.info("listening", "version", sp.Version)

	ready := os.NewFile(4, "ready")
	fmt.Fprintln(ready, adminLn.Addr())
	ready.Close()

	// Standard input is a pipe only the supervisor holds: it closes even if the supervisor is
	// killed outright, so no service can be orphaned.
	orphaned := make(chan struct{})
	go func() {
		io.Copy(io.Discard, os.Stdin)
		close(orphaned)
	}()
	select {
	case err := <-serveErr:
		return err
	case <-orphaned:
		return nil
	case <-drain:
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return nil
	}
}

func (s *service) get(key string) string {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfg[key]
}

func (s *service) num(key string) int {
	n, _ := strconv.Atoi(s.get(key))
	return n
}

func (s *service) millis(key string) time.Duration {
	return time.Duration(s.num(key)) * time.Millisecond
}

func (s *service) reload(w http.ResponseWriter, r *http.Request) {
	next := map[string]string{}
	if err := json.NewDecoder(r.Body).Decode(&next); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.cfgMu.Lock()
	var changed []string
	for k, v := range next {
		if s.cfg[k] != v {
			changed = append(changed, k)
		}
	}
	s.cfg = next
	s.cfgMu.Unlock()
	sort.Strings(changed)
	s.log.info("config reloaded", "changed", strings.Join(changed, ","))
}

// handle registers a route with request accounting around it.
func (s *service) handle(pattern string, h func(r *http.Request) (int, any)) {
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		s.inFlight.Add(1)
		status, body := h(r)
		s.inFlight.Add(-1)
		s.observe(time.Since(start), status)
		writeBody(w, status, body)
	})
}

func (s *service) observe(d time.Duration, status int) {
	s.latency.add(ms(d))
	if status >= 500 {
		s.failures.add(1)
	}
}

func (s *service) gauge(name, unit string, read func() float64) {
	s.gauges = append(s.gauges, gauge{name, unit, func() (float64, bool) { return read(), true }})
}

// percentile adds a gauge that is absent, not zero, while there is nothing to measure.
func (s *service) percentile(name string, w *window, p float64) {
	s.gauges = append(s.gauges, gauge{name, "ms", func() (float64, bool) { return w.pct(p) }})
}

func (s *service) read() []reading {
	n := float64(s.latency.count())
	errPct := 0.0
	if n > 0 {
		errPct = 100 * math.Min(1, float64(s.failures.count())/n)
	}
	out := []reading{
		{"request_rate_rps", "rps", s.perSecond(n)},
		{"error_rate_pct", "percent", errPct},
		{"in_flight", "requests", float64(s.inFlight.Load())},
		{"memory_mb", "MB", memoryMB()},
		{"cpu_pct", "percent", cpuPct()},
	}
	add := func(name, unit string, v float64, ok bool) {
		if ok {
			out = append(out, reading{name, unit, v})
		}
	}
	for _, p := range []struct {
		name string
		p    float64
	}{{"latency_p50_ms", .5}, {"latency_p99_ms", .99}} {
		v, ok := s.latency.pct(p.p)
		add(p.name, "ms", v, ok)
	}
	for _, g := range s.gauges {
		v, ok := g.read()
		add(g.name, g.unit, v, ok)
	}
	for i := range out {
		out[i].Value = math.Round(out[i].Value*100) / 100
	}
	return out
}

func (s *service) perSecond(n float64) float64 {
	span := min(time.Since(s.started), metricWindow).Seconds()
	return n / max(span, 1)
}

// sampled keeps the same requests in every service, so a kept request can be followed end to end.
func (s *service) sampled(req string) bool {
	n := uint32(s.num("access_log_sample"))
	h := fnv.New32a()
	h.Write([]byte(req))
	return n <= 1 || h.Sum32()%n == 0
}

type upstreamError struct {
	status int
	body   string
}

func (e *upstreamError) Error() string { return fmt.Sprintf("%d %s", e.status, e.body) }

// call sends JSON to an upstream and decodes a 2xx reply into out.
func (s *service) call(ctx context.Context, method, url, req string, in, out any, headers ...string) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	hr, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	hr.Header.Set("X-Request-Id", req)
	for i := 0; i+1 < len(headers); i += 2 {
		hr.Header.Set(headers[i], headers[i+1])
	}
	resp, err := s.client.Do(hr)
	if err != nil {
		var ue interface{ Unwrap() error }
		if errors.As(err, &ue) { // drop the URL: ports are noise in a log
			err = ue.Unwrap()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return context.DeadlineExceeded
		}
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return &upstreamError{resp.StatusCode, strings.TrimSpace(string(b))}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

func reqID(r *http.Request) string { return r.Header.Get("X-Request-Id") }

func writeBody(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if body != nil {
		json.NewEncoder(w).Encode(body)
	}
}

func ms(d time.Duration) float64 { return math.Round(float64(d.Microseconds())/100) / 10 }

type logger struct {
	mu  sync.Mutex
	out io.Writer
}

type rawLog struct {
	Time   time.Time      `json:"time"`
	Level  string         `json:"level"`
	Msg    string         `json:"msg"`
	Fields map[string]any `json:"fields,omitempty"`
}

func (l *logger) write(level, msg string, kv []any) {
	line := rawLog{time.Now().UTC(), level, msg, fields(kv)}
	l.mu.Lock()
	defer l.mu.Unlock()
	json.NewEncoder(l.out).Encode(line)
}

func (l *logger) info(msg string, kv ...any)  { l.write("info", msg, kv) }
func (l *logger) warn(msg string, kv ...any)  { l.write("warn", msg, kv) }
func (l *logger) error(msg string, kv ...any) { l.write("error", msg, kv) }

func fields(kv []any) map[string]any {
	m := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		v := kv[i+1]
		if err, ok := v.(error); ok {
			v = err.Error()
		}
		m[kv[i].(string)] = v
	}
	return m
}

// window holds the samples of the last metricWindow.
type window struct {
	mu sync.Mutex
	at []time.Time
	v  []float64
}

func (w *window) add(v float64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.trim()
	w.at, w.v = append(w.at, time.Now()), append(w.v, v)
}

func (w *window) trim() {
	cut := time.Now().Add(-metricWindow)
	i := 0
	for i < len(w.at) && w.at[i].Before(cut) {
		i++
	}
	w.at, w.v = w.at[i:], w.v[i:]
}

func (w *window) count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.trim()
	return len(w.v)
}

func (w *window) mean() (float64, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.trim()
	if len(w.v) == 0 {
		return 0, false
	}
	sum := 0.0
	for _, v := range w.v {
		sum += v
	}
	return sum / float64(len(w.v)), true
}

func (w *window) pct(p float64) (float64, bool) {
	w.mu.Lock()
	w.trim()
	vals := append([]float64(nil), w.v...)
	w.mu.Unlock()
	if len(vals) == 0 {
		return 0, false
	}
	sort.Float64s(vals)
	return vals[int(math.Ceil(p*float64(len(vals))))-1], true
}

// gate is a counting semaphore whose size can change while in use and whose queue is bounded.
type gate struct {
	mu      sync.Mutex
	size    func() int
	inUse   int
	waiters []chan struct{}
}

func (g *gate) acquire(maxQueue int) bool {
	g.mu.Lock()
	if g.inUse < g.size() {
		g.inUse++
		g.mu.Unlock()
		return true
	}
	if len(g.waiters) >= maxQueue {
		g.mu.Unlock()
		return false
	}
	ch := make(chan struct{})
	g.waiters = append(g.waiters, ch)
	g.mu.Unlock()
	<-ch
	return true
}

func (g *gate) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.inUse--
	for len(g.waiters) > 0 && g.inUse < g.size() {
		close(g.waiters[0])
		g.waiters = g.waiters[1:]
		g.inUse++
	}
}

func (g *gate) stats() (inUse, queued int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.inUse, len(g.waiters)
}

func memoryMB() float64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return float64(m.HeapInuse+m.StackInuse+m.MSpanInuse+m.GCSys) / (1 << 20)
}

var cpuState struct {
	sync.Mutex
	at  time.Time
	cpu time.Duration
}

// cpuPct is the CPU used since the previous call, where 100 is one full core.
func cpuPct() float64 {
	var ru syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &ru) != nil {
		return 0
	}
	used := time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
	now := time.Now()
	cpuState.Lock()
	defer cpuState.Unlock()
	wall, spent := now.Sub(cpuState.at), used-cpuState.cpu
	first := cpuState.at.IsZero()
	cpuState.at, cpuState.cpu = now, used
	if first || wall <= 0 {
		return 0
	}
	return 100 * float64(spent) / float64(wall)
}
