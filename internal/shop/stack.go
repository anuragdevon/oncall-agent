package shop

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/incident"
)

// warmUp lets caches fill and percentiles settle before the evidence window opens.
const warmUp = 6 * time.Second

type StartOptions struct {
	Incident string        // "inc-01" to "inc-12"
	DataDir  string        // default: a temporary directory, removed by Close
	Healthy  time.Duration // normal running before things go wrong; default 25s
	Broken   time.Duration // how much of the outage Capture records; default 40s
}

// Control is what a fix needs from a running shop. *Stack and *Client implement it.
type Control interface {
	Plan(ctx context.Context, f incident.Fix) (incident.Plan, error)
	Apply(ctx context.Context, key string, f incident.Fix, want incident.Plan) error
	Applied(ctx context.Context, key string) (bool, error)
	Healthy(ctx context.Context) (bool, string)
}

// fixAuthor signs the config changes made by Apply, so they are never taken for the cause.
const fixAuthor = "oncall-agent"

type appliedFix struct {
	Fix  incident.Fix `json:"fix"`
	Done bool         `json:"done"`
	At   time.Time    `json:"at"`
}

// state is what must survive a restart of the supervisor. It is saved on every change.
type state struct {
	ID       string                       `json:"id"`
	Incident string                       `json:"incident"`
	Versions map[string]string            `json:"versions"`
	Config   map[string]map[string]string `json:"config"`
	Deploys  []incident.Deploy            `json:"deploys"`
	Changes  []incident.ConfigChange      `json:"changes"`
	Applied  map[string]*appliedFix       `json:"applied"`
}

type Stack struct {
	opt     StartOptions
	sc      *scenario
	tempDir bool
	ctx     context.Context
	stop    context.CancelFunc
	wg      sync.WaitGroup
	admin   *http.Client

	applyMu sync.Mutex // one fix at a time

	mu         sync.Mutex
	st         state
	listeners  map[string]*os.File
	urls       map[string]string
	procs      map[string]*proc
	restarts   map[string]int
	logs       []incident.LogLine
	series     map[string]*incident.Series
	order      []string
	alert      *incident.Alert
	alerted    chan struct{}
	windowFrom time.Time
	brokeAt    time.Time
	broke      chan struct{}
	changedAt  time.Time
	load       load
	closed     bool
}

type proc struct {
	name, version, admin string
	cmd                  *exec.Cmd
	stdin                io.Closer
	started              time.Time
	stopping             bool
	exited               chan struct{}
}

// Start launches the shop, begins traffic and schedules the incident. It returns once every
// service is up, while the shop is still healthy.
func Start(ctx context.Context, opt StartOptions) (*Stack, error) {
	if os.Getenv(childEnv) != "" {
		return nil, errors.New("shop: Start called inside a service process; call shop.MaybeRunService first in main")
	}
	sc := scenarioByID(opt.Incident)
	if sc == nil {
		return nil, fmt.Errorf("shop: unknown incident %q", opt.Incident)
	}
	if opt.Healthy <= 0 {
		opt.Healthy = 25 * time.Second
	}
	if opt.Broken <= 0 {
		opt.Broken = 40 * time.Second
	}
	s := &Stack{
		opt: opt, sc: sc, admin: &http.Client{Timeout: 10 * time.Second},
		listeners: map[string]*os.File{}, urls: map[string]string{}, procs: map[string]*proc{},
		restarts: map[string]int{}, series: map[string]*incident.Series{},
		alerted: make(chan struct{}), broke: make(chan struct{}),
	}
	s.ctx, s.stop = context.WithCancel(ctx)
	if err := s.start(); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Stack) start() error {
	if s.opt.DataDir == "" {
		dir, err := os.MkdirTemp("", "shop-")
		if err != nil {
			return err
		}
		s.opt.DataDir, s.tempDir = dir, true
	}
	if err := os.MkdirAll(s.opt.DataDir, 0o755); err != nil {
		return err
	}
	fixed, err := s.loadState()
	if err != nil {
		return err
	}
	if err := s.rotateToken(time.Now().Add(90*24*time.Hour), "k-0412"); err != nil {
		return err
	}
	for _, name := range serviceNames {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		f, err := ln.(*net.TCPListener).File()
		s.urls[name] = "http://" + ln.Addr().String()
		ln.Close()
		if err != nil {
			return err
		}
		s.listeners[name] = f
	}
	if s.sc.prepare != nil && !fixed {
		if err := s.sc.prepare(s); err != nil {
			return err
		}
	}
	for _, name := range slices.Backward(serviceNames) {
		if err := s.launch(name); err != nil {
			return err
		}
	}
	s.mu.Lock()
	s.load = s.sc.before
	if fixed {
		s.load = s.sc.after
	}
	s.mu.Unlock()
	s.goRun(s.generate)
	s.goRun(s.scrape)
	s.goRun(func() { s.timeline(fixed) })
	return nil
}

func (s *Stack) goRun(f func()) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		f()
	}()
}

// loadState reports whether the directory holds a shop that has already been fixed. Anything else
// starts from scratch.
func (s *Stack) loadState() (fixed bool, err error) {
	b, err := os.ReadFile(s.statePath())
	if err == nil {
		var old state
		if err := json.Unmarshal(b, &old); err != nil {
			return false, fmt.Errorf("%s: %w", s.statePath(), err)
		}
		if old.Incident != s.opt.Incident {
			return false, fmt.Errorf("shop: %s holds %s, not %s", s.opt.DataDir, old.Incident, s.opt.Incident)
		}
		if len(old.Applied) > 0 {
			s.st = old
			if s.st.ID == "" {
				s.st.ID = rand.Text()
			}
			return true, nil
		}
		for _, f := range []string{dbFile, dbFile + "-wal", dbFile + "-shm"} {
			if err := os.Remove(filepath.Join(s.opt.DataDir, f)); err != nil && !os.IsNotExist(err) {
				return false, err
			}
		}
	} else if !os.IsNotExist(err) {
		return false, err
	}
	s.st = s.sc.initialState(time.Now())
	if err := seedDB(s.opt.DataDir, s.sc.orderCount()); err != nil {
		return false, err
	}
	return false, s.saveState()
}

func (s *Stack) statePath() string { return filepath.Join(s.opt.DataDir, "state.json") }

func (s *Stack) saveState() error {
	b, err := json.MarshalIndent(s.st, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.Create(s.statePath() + ".tmp")
	if err != nil {
		return err
	}
	_, err = tmp.Write(b)
	if err := errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.statePath())
}

// launch starts a process for a service on its long-lived socket and waits until it is ready.
func (s *Stack) launch(name string) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("shop: closed")
	}
	sp := spec{
		Name: name, Version: s.st.Versions[name], Dir: s.opt.DataDir,
		Config: maps.Clone(s.st.Config[name]), Upstreams: maps.Clone(s.urls),
	}
	s.mu.Unlock()
	if name == cardnetName {
		sp.Config = map[string]string{"signing_secret": signingSecret}
	}
	raw, err := json.Marshal(sp)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		return err
	}
	readyR, readyW, err := os.Pipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), childEnv+"="+string(raw))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdinR, outW, &stderr
	cmd.ExtraFiles = []*os.File{s.listeners[name], readyW}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // Ctrl-C reaches the supervisor only
	err = cmd.Start()
	stdinR.Close()
	outW.Close()
	readyW.Close()
	defer readyR.Close()
	if err != nil {
		stdinW.Close()
		outR.Close()
		return err
	}
	p := &proc{name: name, version: sp.Version, cmd: cmd, stdin: stdinW, started: time.Now(), exited: make(chan struct{})}
	logsDone := make(chan struct{})
	go func() {
		defer close(logsDone)
		defer outR.Close()
		s.collect(name, outR)
	}()
	go func() {
		cmd.Wait()
		<-logsDone
		stdinW.Close()
		close(p.exited)
	}()

	readyR.SetReadDeadline(time.Now().Add(20 * time.Second))
	line, err := bufio.NewReader(readyR).ReadString('\n')
	if err != nil {
		cmd.Process.Kill()
		<-p.exited
		return fmt.Errorf("shop: %s did not start: %w: %s", name, err, strings.TrimSpace(stderr.String()))
	}
	p.admin = "http://" + strings.TrimSpace(line)

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cmd.Process.Kill()
		<-p.exited
		return errors.New("shop: closed")
	}
	s.procs[name] = p
	s.mu.Unlock()
	s.goRun(func() { s.watch(p) })
	return nil
}

// restartDelay is how long an exited service stays down before it is started again.
const restartDelay = 4 * time.Second

// watch restarts a service that exits when nobody asked it to.
func (s *Stack) watch(p *proc) {
	<-p.exited
	s.mu.Lock()
	if p.stopping || s.closed {
		s.mu.Unlock()
		return
	}
	p.stopping = true
	delete(s.procs, p.name)
	s.restarts[p.name]++
	n := s.restarts[p.name]
	s.mu.Unlock()
	s.addLog(p.name, rawLog{time.Now().UTC(), "error", "process exited, restarting", fields([]any{
		"exit_code", p.cmd.ProcessState.ExitCode(), "uptime_s", int(time.Since(p.started).Seconds()),
		"restarts", n, "delay_ms", restartDelay.Milliseconds()})})
	select {
	case <-time.After(restartDelay):
	case <-s.ctx.Done():
		return
	}
	s.mu.Lock()
	replaced := s.procs[p.name] != nil // a fix got there first
	s.mu.Unlock()
	if replaced {
		return
	}
	if err := s.launch(p.name); err != nil && s.ctx.Err() == nil {
		s.addLog(p.name, rawLog{time.Now().UTC(), "error", "restart failed", fields([]any{"err", err})})
	}
}

// retire drains a process and waits for it to go, by force if it will not.
func (s *Stack) retire(p *proc) {
	if p == nil {
		return
	}
	s.mu.Lock()
	p.stopping = true
	s.mu.Unlock()
	s.post(p, "/drain", nil)
	select {
	case <-p.exited:
	case <-time.After(4 * time.Second):
		p.cmd.Process.Kill()
		<-p.exited
	}
}

func (s *Stack) proc(name string) *proc {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.procs[name]
}

// restart stops the running process first; the socket stays open, so callers wait instead of failing.
func (s *Stack) restart(name string) error {
	old := s.proc(name)
	s.retire(old)
	if now := s.proc(name); now != nil && now != old {
		return nil
	}
	return s.launch(name)
}

// deploy starts the new version beside the old one, then drains the old one.
func (s *Stack) deploy(name, version, summary, diff string) error {
	s.mu.Lock()
	prev := s.st.Versions[name]
	s.st.Versions[name] = version
	s.st.Deploys = append(s.st.Deploys, incident.Deploy{
		Time: now(), Service: name, Version: version, Prev: prev, Summary: summary, Diff: diff})
	err := s.saveState()
	old := s.procs[name]
	if old != nil {
		old.stopping = true
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if err := s.launch(name); err != nil {
		s.mu.Lock()
		if old != nil {
			old.stopping = false // it is still the one serving
		}
		s.mu.Unlock()
		return err
	}
	s.retire(old)
	return nil
}

func (s *Stack) setConfig(name, key, value, author string) error {
	s.mu.Lock()
	old := s.st.Config[name][key]
	if old == value {
		s.mu.Unlock()
		return nil
	}
	s.st.Config[name][key] = value
	s.st.Changes = append(s.st.Changes, incident.ConfigChange{
		Time: now(), Service: name, Key: key, Old: old, New: value, Author: author})
	err := s.saveState()
	cfg, p := maps.Clone(s.st.Config[name]), s.procs[name]
	s.mu.Unlock()
	if err != nil || p == nil { // not running: it reads the new value when it starts
		return err
	}
	return s.post(p, "/config", cfg)
}

func (s *Stack) post(p *proc, path string, body any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	resp, err := s.admin.Post(p.admin+path, "application/json", bytes.NewReader(b))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %s", p.name, path, resp.Status)
	}
	return nil
}

// ask posts to whichever process currently runs a service.
func (s *Stack) ask(name, path string, body any) error {
	p := s.proc(name)
	if p == nil {
		return fmt.Errorf("%s is not running", name)
	}
	return s.post(p, path, body)
}

const signingSecret = "shop-local-signing-secret"

func (s *Stack) rotateToken(expires time.Time, kid string) error {
	path := filepath.Join(s.opt.DataDir, tokenFile)
	tok := mintToken([]byte(signingSecret), claims{KeyID: kid, Expires: expires.UTC().Truncate(time.Second)})
	if err := os.WriteFile(path+".tmp", []byte(tok), 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// timeline runs the incident: some ordinary changes while healthy, then what goes wrong.
func (s *Stack) timeline(fixed bool) {
	if !s.sleep(warmUp) {
		return
	}
	s.mu.Lock()
	s.windowFrom = time.Now()
	s.mu.Unlock()
	if fixed {
		return
	}
	breakAt := time.Now().Add(s.opt.Healthy)
	for _, e := range s.sc.events {
		// Offsets are written for a 25 s healthy period and shrink with a shorter one.
		off := e.at
		if off < 0 {
			off = time.Duration(float64(off) * min(1, s.opt.Healthy.Seconds()/25))
		}
		if !s.sleep(time.Until(breakAt.Add(off))) {
			return
		}
		if err := e.do(s); err != nil && s.ctx.Err() == nil {
			fmt.Fprintf(os.Stderr, "shop: %s: %v\n", s.sc.id, err)
		}
	}
	if !s.sleep(time.Until(breakAt)) {
		return
	}
	s.mu.Lock()
	s.brokeAt = breakAt
	s.mu.Unlock()
	close(s.broke)
}

func (s *Stack) sleep(d time.Duration) bool {
	select {
	case <-time.After(max(0, d)):
		return true
	case <-s.ctx.Done():
		return false
	}
}

func (s *Stack) collect(name string, r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var l rawLog
		if name == cardnetName || json.Unmarshal(sc.Bytes(), &l) != nil {
			continue // the provider's own logs are not ours to read
		}
		s.addLog(name, l)
	}
}

// keepLogs bounds a long-running stack; a capture needs a tenth of it.
const keepLogs = 40000

func (s *Stack) addLog(name string, l rawLog) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logs = append(s.logs, incident.LogLine{Time: l.Time, Service: name, Level: l.Level, Msg: l.Msg, Fields: l.Fields})
	if len(s.logs) > keepLogs {
		s.logs = slices.Clone(s.logs[keepLogs/4:])
	}
}

func now() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }

const keepPoints = 900

func (s *Stack) scrape() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	client := &http.Client{Timeout: 900 * time.Millisecond}
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
		}
		at := now()
		for _, name := range serviceNames {
			if name == cardnetName {
				continue
			}
			p := s.proc(name)
			var got []reading
			if p != nil {
				if resp, err := client.Get(p.admin + "/metrics"); err == nil {
					json.NewDecoder(resp.Body).Decode(&got)
					resp.Body.Close()
				}
			}
			s.mu.Lock()
			got = append(got, reading{"restarts_total", "restarts", float64(s.restarts[name])})
			for _, r := range got {
				s.addPoint(name, r, at)
			}
			s.mu.Unlock()
		}
		s.checkAlert(at)
	}
}

func (s *Stack) addPoint(service string, r reading, at time.Time) {
	id := "M:" + service + "." + r.Name
	m := s.series[id]
	if m == nil {
		m = &incident.Series{ID: id, Service: service, Name: r.Name, Unit: r.Unit}
		s.series[id] = m
		s.order = append(s.order, id)
	}
	m.Points = append(m.Points, incident.Point{T: at, V: r.Value})
	if len(m.Points) > keepPoints {
		m.Points = slices.Clone(m.Points[keepPoints/4:])
	}
}

// alertAfter is how many readings in a row must be over the limit.
const alertAfter = 3

func (s *Stack) checkAlert(at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.sc.rule
	m := s.series[r.id()]
	if s.alert != nil || s.windowFrom.IsZero() || m == nil || len(m.Points) < alertAfter {
		return
	}
	last := m.Points[len(m.Points)-alertAfter:]
	for _, p := range last {
		if p.V <= r.limit || p.T.Before(s.windowFrom) {
			return
		}
	}
	s.alert = &incident.Alert{
		Title: r.title, Service: r.service, FiredAt: at,
		Detail: fmt.Sprintf("%s on %s was above %g for %d s (%.1f when the alert fired)", r.metric, r.service, r.limit, alertAfter, last[alertAfter-1].V),
	}
	close(s.alerted)
}

// WaitAlert blocks until the alert fires.
func (s *Stack) WaitAlert(ctx context.Context) (incident.Alert, error) {
	select {
	case <-s.alerted:
		s.mu.Lock()
		defer s.mu.Unlock()
		return *s.alert, nil
	case <-ctx.Done():
		return incident.Alert{}, ctx.Err()
	case <-s.ctx.Done():
		return incident.Alert{}, errors.New("shop: stopped")
	}
}

// Plan says what the fix would do here now.
func (s *Stack) Plan(_ context.Context, f incident.Fix) (incident.Plan, error) {
	if err := s.checkFix(f); err != nil {
		return incident.Plan{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.plan(f), nil
}

func (s *Stack) plan(f incident.Fix) incident.Plan {
	p := incident.Plan{Target: s.st.ID}
	switch f.Kind {
	case incident.FixRollback:
		p.From, p.To = s.st.Versions[f.Service], s.rollbackTarget(f)
	case incident.FixRestart:
		p.From = s.st.Versions[f.Service]
	case incident.FixSetConfig:
		p.From, p.To = s.st.Config[f.Service][f.Key], f.Value
	}
	return p
}

// Apply performs a fix once per key, and only if it would still do what want says. Repeating a finished key does nothing. A key whose earlier
// attempt was cut short runs again, which is safe: each fix sets a target, or repeats a restart.
func (s *Stack) Apply(ctx context.Context, key string, f incident.Fix, want incident.Plan) error {
	if key == "" {
		return errors.New("shop: a fix needs a key")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	f.Reason = ""
	if err := s.checkFix(f); err != nil {
		return err
	}
	s.mu.Lock()
	rec := s.st.Applied[key]
	if rec != nil && rec.Fix != f {
		s.mu.Unlock()
		return fmt.Errorf("shop: key %q was already used for a different fix", key)
	}
	if rec != nil && rec.Done {
		s.mu.Unlock()
		return nil
	}
	if want.Target != s.st.ID {
		s.mu.Unlock()
		return errors.New("shop: this fix was approved for a different shop")
	}
	if got := s.plan(f); rec == nil && got != want {
		s.mu.Unlock()
		return fmt.Errorf("shop: things changed since the fix was approved: it would now go from %q to %q, not from %q to %q", got.From, got.To, want.From, want.To)
	}
	rec = &appliedFix{Fix: f, At: now()}
	s.st.Applied[key] = rec
	err := s.saveState()
	target := s.rollbackTarget(f)
	current := s.st.Versions[f.Service]
	s.mu.Unlock()
	if err != nil {
		return err
	}

	switch f.Kind {
	case incident.FixRollback:
		if current != target {
			err = s.deploy(f.Service, target, "Roll back to "+target, "")
		} else if s.proc(f.Service) == nil || s.proc(f.Service).version != target {
			err = s.restart(f.Service) // an earlier attempt stopped before the new process was up
		}
	case incident.FixRestart:
		err = s.restart(f.Service)
	case incident.FixSetConfig:
		err = s.setConfig(f.Service, f.Key, f.Value, fixAuthor)
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec.Done = true
	s.changedAt = time.Now()
	return s.saveState()
}

func (s *Stack) checkFix(f incident.Fix) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.Kind == incident.FixNone {
		return nil
	}
	cfg, ok := s.st.Config[f.Service]
	if !ok {
		return fmt.Errorf("shop: %q is not a service we run", f.Service)
	}
	switch f.Kind {
	case incident.FixRestart:
	case incident.FixRollback:
		if s.rollbackTarget(f) == "" {
			return fmt.Errorf("shop: %s has no earlier version to go back to", f.Service)
		}
	case incident.FixSetConfig:
		old, ok := cfg[f.Key]
		if !ok {
			return fmt.Errorf("shop: %s has no setting %q", f.Service, f.Key)
		}
		if _, err := strconv.Atoi(old); err == nil {
			if n, err := strconv.Atoi(f.Value); err != nil || n < 0 {
				return fmt.Errorf("shop: %s must be a whole number, not %q", f.Key, f.Value)
			}
		}
		if _, err := strconv.ParseBool(old); err == nil && old != "0" && old != "1" && f.Value != "true" && f.Value != "false" {
			return fmt.Errorf("shop: %s must be true or false, not %q", f.Key, f.Value)
		}
	default:
		return fmt.Errorf("shop: unknown kind of fix %q", f.Kind)
	}
	return nil
}

// rollbackTarget is the version before the service's latest release, ignoring rollbacks.
func (s *Stack) rollbackTarget(f incident.Fix) string {
	for _, d := range slices.Backward(s.st.Deploys) {
		if d.Service == f.Service && !strings.HasPrefix(d.Summary, "Roll back to ") {
			return d.Prev
		}
	}
	return ""
}

// Applied reports whether the fix with this key ran. It waits for one in progress, and returns an
// error for one that was cut short, because part of it may have taken effect.
func (s *Stack) Applied(_ context.Context, key string) (bool, error) {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.st.Applied[key]
	if rec != nil && !rec.Done {
		return false, errors.New("shop: the fix started but did not finish, so part of it may have taken effect")
	}
	return rec != nil, nil
}

// Healthy reports whether the alert condition has been clear for the last few readings. Readings
// that still contain requests from before the latest fix do not count.
func (s *Stack) Healthy(context.Context) (bool, string) {
	const need = 4
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.sc.rule
	m := s.series[r.id()]
	if m == nil || len(m.Points) == 0 {
		return false, "no readings yet"
	}
	last := m.Points[len(m.Points)-1]
	if age := time.Since(last.T); age > 3*time.Second {
		return false, fmt.Sprintf("%s has not reported %s for %.0f s", r.service, r.metric, age.Seconds())
	}
	from, clear := s.changedAt, 0
	if !from.IsZero() {
		from = from.Add(metricWindow)
	}
	for _, p := range slices.Backward(m.Points) {
		if p.T.Before(from) || clear == need {
			break
		}
		if p.V > r.limit {
			return false, fmt.Sprintf("%s on %s is %.1f, limit %g", r.metric, r.service, p.V, r.limit)
		}
		clear++
	}
	if clear < need {
		return false, "waiting for fresh readings"
	}
	return true, fmt.Sprintf("%s on %s is %.1f, limit %g", r.metric, r.service, last.V, r.limit)
}

// WaitHealthy polls until the shop is healthy or ctx ends.
func (s *Stack) WaitHealthy(ctx context.Context) error { return waitHealthy(ctx, s) }

func waitHealthy(ctx context.Context, c Control) error {
	for {
		ok, why := c.Healthy(ctx)
		if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("still unhealthy: %s", why)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// Close stops traffic and every process, and removes a temporary data directory. It is safe to repeat.
func (s *Stack) Close() error {
	s.stop()
	s.mu.Lock()
	s.closed = true
	procs := slices.Collect(maps.Values(s.procs))
	for _, p := range procs {
		p.stopping = true
	}
	s.mu.Unlock()
	for _, p := range procs {
		p.stdin.Close()
	}
	for _, p := range procs {
		select {
		case <-p.exited:
		case <-time.After(2 * time.Second):
			p.cmd.Process.Kill()
			<-p.exited
		}
	}
	s.wg.Wait()
	for _, f := range s.listeners {
		f.Close()
	}
	if s.tempDir {
		return os.RemoveAll(s.opt.DataDir)
	}
	return nil
}
