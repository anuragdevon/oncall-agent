package shop

import (
	"crypto/rand"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/anuragdevon/oncall-agent/internal/incident"
)

var serviceNames = []string{gatewayName, ordersName, cacheName, paymentsName, cardnetName}

var topology = []incident.Service{
	{Name: gatewayName, DependsOn: []string{ordersName}},
	{Name: ordersName, DependsOn: []string{cacheName, paymentsName}},
	{Name: cacheName, DependsOn: []string{}},
	{Name: paymentsName, DependsOn: []string{cardnetName}},
	{Name: cardnetName, DependsOn: []string{}},
}

type settings = map[string]map[string]string

var defaultConfig = settings{
	gatewayName: {"max_in_flight": "64", "orders_timeout_ms": "6000", "access_log_sample": "3"},
	ordersName: {
		"db_pool_size": "8", "db_acquire_timeout_ms": "500", "slow_query_ms": "200", "cache_timeout_ms": "150",
		"payments_timeout_ms": "1500", "payments_max_attempts": "2", "payments_retry_backoff_ms": "100",
		"stock_reconcile_enabled": "true", "stock_reconcile_batch": "160", "backup_rate_mb_s": "3", "access_log_sample": "3",
	},
	cacheName: {"ttl_s": "10", "max_entries": "5000", "snapshot_interval_s": "5"},
	paymentsName: {
		"cardnet_timeout_ms": "800", "cardnet_pool_size": "32", "max_queue": "64", "memory_limit_mb": "128",
		"cardnet_api_version": "2026-06", "access_log_sample": "3",
	},
}

var defaultVersions = map[string]string{
	gatewayName: "2.9.4", ordersName: "5.2.0", cacheName: "1.6.2", paymentsName: "3.7.3", cardnetName: "2",
}

// Releases and settings from before the evidence window. Each leads to the defaults above.
var (
	pastGateway = incident.Deploy{Service: gatewayName, Version: "2.9.4", Prev: "2.9.3", Summary: "Return Retry-After on 503"}
	pastOrders  = incident.Deploy{Service: ordersName, Version: "5.2.0", Prev: "5.1.7", Summary: "Show item count in order history"}
	pastIndexes = incident.Deploy{Service: ordersName, Version: "5.2.0", Prev: "5.1.7", Summary: "Check indexes when orders starts and create any that are missing",
		Diff: "+\tfor _, ix := range indexes {\n+\t\tcreated += o.ensureIndex(ix) // runs before we accept traffic\n+\t}"}
	pastCache    = incident.Deploy{Service: cacheName, Version: "1.6.2", Prev: "1.6.1", Summary: "Report entry count as a metric"}
	pastPayments = incident.Deploy{Service: paymentsName, Version: "3.7.3", Prev: "3.7.2", Summary: "Log the order reference with each charge"}

	pastCacheTimeout = incident.ConfigChange{Service: ordersName, Key: "cache_timeout_ms", Old: "200", New: "150", Author: "meera"}
	pastGwTimeout    = incident.ConfigChange{Service: gatewayName, Key: "orders_timeout_ms", Old: "5000", New: "6000", Author: "rohit"}
	pastEntries      = incident.ConfigChange{Service: cacheName, Key: "max_entries", Old: "2000", New: "5000", Author: "meera"}
	pastAPIVersion   = incident.ConfigChange{Service: paymentsName, Key: "cardnet_api_version", Old: "2025-11", New: "2026-06", Author: "farah"}
)

type rule struct {
	service, metric string
	limit           float64
	title           string
}

func (r rule) id() string { return "M:" + r.service + "." + r.metric }

var (
	gatewayErrors = rule{gatewayName, "error_rate_pct", 5, "Gateway 5xx rate above 5%"}
	stockSlow     = rule{gatewayName, "latency_p99_ms", 600, "Gateway p99 latency above 600 ms"}
	historySlow   = rule{gatewayName, "latency_p99_ms", 450, "Gateway p99 latency above 450 ms"}
	ordersErrors  = rule{ordersName, "error_rate_pct", 5, "Orders 5xx rate above 5%"}
	ordersLatency = rule{ordersName, "latency_p99_ms", 800, "Orders p99 latency above 800 ms"}
	paymentsSlow  = rule{paymentsName, "latency_p99_ms", 700, "Payments p99 latency above 700 ms"}
)

// event is a step of an incident, timed from the moment things go wrong (negative is before).
type event struct {
	at time.Duration
	do func(*Stack) error
}

type scenario struct {
	id       string
	name     string // human title; appears in truth only
	service  string
	cause    incident.Cause
	heldOut  bool
	fix      incident.Fix
	also     []incident.Fix // other fixes that work
	story    string
	rule     rule
	config   settings
	orders   int
	past     []incident.Deploy
	pastCfg  []incident.ConfigChange
	before   load
	after    load // customers once the incident is under way, for a shop reopened after a fix
	prepare  func(*Stack) error
	events   []event
	evidence func(view) [][]string
}

func scenarioByID(id string) *scenario {
	for i := range scenarios {
		if scenarios[i].id == id {
			return &scenarios[i]
		}
	}
	return nil
}

func (sc *scenario) orderCount() int {
	if sc.orders > 0 {
		return sc.orders
	}
	return 9000
}

func (sc *scenario) initialState(at time.Time) state {
	st := state{
		ID: rand.Text(), Incident: sc.id, Versions: maps.Clone(defaultVersions), Config: settings{}, Applied: map[string]*appliedFix{},
	}
	for svc, kv := range defaultConfig {
		st.Config[svc] = maps.Clone(kv)
		maps.Copy(st.Config[svc], sc.config[svc])
	}
	at = at.UTC().Truncate(time.Second)
	for i, d := range sc.past {
		d.Time = at.Add(-time.Duration(len(sc.past)-i)*27*time.Hour - time.Duration(i*i*17+len(sc.id+d.Summary))*time.Minute)
		st.Deploys = append(st.Deploys, d)
	}
	for i, c := range sc.pastCfg {
		c.Time = at.Add(-time.Duration(len(sc.pastCfg)-i)*41*time.Hour - time.Duration(len(c.Key)*7+i)*time.Minute)
		st.Changes = append(st.Changes, c)
	}
	return st
}

// with returns a copy of l changed by f.
func (l load) with(f func(*load)) load { f(&l); return l }

func deploy(at time.Duration, svc, version, summary, diff string) event {
	return event{at, func(s *Stack) error { return s.deploy(svc, version, summary, diff) }}
}

func setConfig(at time.Duration, svc, key, value, author string) event {
	return event{at, func(s *Stack) error { return s.setConfig(svc, key, value, author) }}
}

func job(at time.Duration, name string) event {
	return event{at, func(s *Stack) error { return s.ask(ordersName, "/jobs/"+name, nil) }}
}

func provider(at time.Duration, m cardnetMode) event {
	return event{at, func(s *Stack) error { return s.ask(cardnetName, "/mode", m) }}
}

func customers(at time.Duration, l load) event {
	return event{at, func(s *Stack) error { s.setLoad(l); return nil }}
}

const second = time.Second

var receiptLoad = normalLoad.with(func(l *load) { l.fullReceiptPct = 75 })
var shippedCancels = normalLoad.with(func(l *load) { l.cancelShipped = 3 })
var saleLoad = normalLoad.with(func(l *load) { l.rps, l.browse, l.history, l.saleReferrer = 150, 24, 4, 88 })
var historyLoad = normalLoad.with(func(l *load) { l.rps = 22 })
var steadyCheckouts = normalLoad.with(func(l *load) { l.rps = 34 })

var scenarios = []scenario{
	{
		id: "inc-01", name: "Receipts that are never let go", service: paymentsName, cause: "memory_leak",
		fix:   incident.Fix{Kind: incident.FixRestart, Service: paymentsName, Reason: "Frees the memory for now; receipts need a size or age limit in code."},
		story: "Payments keeps every itemised receipt it renders and never removes one. Memory climbs to the 128 MB limit, the process is killed, and charges in flight fail until it is back. Then it starts again.",
		rule:  gatewayErrors, past: []incident.Deploy{pastCache, pastGateway}, pastCfg: []incident.ConfigChange{pastGwTimeout},
		before: receiptLoad, after: receiptLoad,
		events: []event{
			deploy(-7*second, ordersName, "5.2.1", "Trim whitespace in customer notes",
				"-\tnote := in.Note\n+\tnote := strings.TrimSpace(in.Note)"),
		},
		evidence: func(v view) [][]string {
			return [][]string{
				{"M:payments.memory_mb"},
				append(v.logs(paymentsName, "process exited, restarting", nil), "M:payments.restarts_total"),
			}
		},
	},
	{
		id: "inc-02", name: "Stock count holds everyone up", service: ordersName, cause: "lock_contention",
		fix:   incident.Fix{Kind: incident.FixSetConfig, Service: ordersName, Key: "stock_reconcile_enabled", Value: "false", Reason: "Stops the job that holds the stock lock; run it off-peak or in small batches."},
		story: "The stock reconcile job holds the stock lock while it writes a whole batch to disk. Every checkout needs that lock, so they queue behind it although the database and CPU are idle.",
		rule:  stockSlow, past: []incident.Deploy{pastPayments, pastCache}, pastCfg: []incident.ConfigChange{pastEntries},
		before: normalLoad, after: normalLoad,
		events: []event{
			setConfig(-9*second, ordersName, "db_pool_size", "10", "farah"),
			job(0, "reconcile"),
		},
		evidence: func(v view) [][]string {
			return [][]string{
				append(v.logs(ordersName, "stock reservation was slow", nil), "M:orders.stock_lock_wait_p99_ms"),
				append(slices.Concat(v.logs(ordersName, "stock reconcile started", nil), v.logs(ordersName, "stock reconcile progress", nil)),
					"M:orders.db_query_p99_ms", "M:orders.db_pool_wait_p99_ms", "M:orders.cpu_pct", "M:orders.latency_p99_ms", "M:gateway.latency_p99_ms"),
			}
		},
	},
	{
		id: "inc-03", name: "The old token was still in memory", service: paymentsName, cause: "expired_credential", heldOut: true,
		fix:   incident.Fix{Kind: incident.FixRestart, Service: paymentsName, Reason: "Loads the token that was already rotated on disk."},
		story: "The card provider token was rotated on disk in time, but payments only reads it at startup. When the old one passed its expiry the provider began to answer 401 and every charge failed.",
		rule:  gatewayErrors, past: []incident.Deploy{pastGateway, pastPayments}, pastCfg: []incident.ConfigChange{pastAPIVersion},
		before: normalLoad, after: normalLoad,
		prepare: func(s *Stack) error {
			return s.rotateToken(time.Now().Add(warmUp+s.opt.Healthy+2*time.Second), "k-0318")
		},
		events: []event{
			{-17 * second, func(s *Stack) error { return s.rotateToken(time.Now().Add(90*24*time.Hour), "k-0412") }},
			setConfig(-5*second, paymentsName, "cardnet_pool_size", "24", "rohit"),
		},
		evidence: func(v view) [][]string {
			return [][]string{
				v.logs(paymentsName, "cardnet request failed", status(401)),
				append(slices.Concat(v.logs(paymentsName, "cardnet token file changed on disk", nil), v.logs(ordersName, "checkout failed", nil)),
					"M:payments.cardnet_error_rate_pct", "M:payments.error_rate_pct", "M:orders.error_rate_pct", "M:gateway.error_rate_pct"),
			}
		},
	},
	{
		id: "inc-04", name: "A comma in the amount", service: paymentsName, cause: "bad_deploy",
		fix:   incident.Fix{Kind: incident.FixRollback, Service: paymentsName, Reason: "The previous release sends plain amounts."},
		story: "Payments 3.8.0 formats amounts with the invoice formatter, which groups thousands. The card provider refuses \"1,249.00\", so every basket of 1,000 or more fails while smaller ones go through.",
		rule:  gatewayErrors, past: []incident.Deploy{pastOrders, pastPayments}, pastCfg: []incident.ConfigChange{pastGwTimeout},
		before: normalLoad, after: normalLoad,
		events: []event{
			setConfig(-10*second, ordersName, "cache_timeout_ms", "120", "meera"),
			deploy(0, paymentsName, "3.8.0", "Use the shared money formatter",
				"-\tamount := fmt.Sprintf(\"%d.%02d\", c.Cents/100, c.Cents%100)\n+\tamount := money.Format(c.Cents) // same helper as invoices"),
			deploy(5*second, gatewayName, "2.9.5", "Add client address to access logs",
				"+\t\"client\", r.Header.Get(\"X-Client\"),"),
		},
		evidence: func(v view) [][]string {
			return [][]string{
				v.deploys(paymentsName, "3.8.0"),
				append(v.logs(paymentsName, "cardnet request failed", status(400)), "M:payments.cardnet_error_rate_pct", "M:payments.error_rate_pct"),
			}
		},
	},
	{
		id: "inc-05", name: "Just the nightly backup", service: ordersName, cause: "no_fault",
		fix:   incident.Fix{Kind: incident.FixNone, Reason: "Latency recovered by itself and no request failed."},
		story: "The nightly backup held the database write lock for about two seconds. New orders waited, then went through. Nothing failed and latency was back to normal within seconds of the alert.",
		rule:  ordersLatency, past: []incident.Deploy{pastCache, pastPayments}, pastCfg: []incident.ConfigChange{pastCacheTimeout},
		orders: 20000,
		config: settings{ordersName: {"db_pool_size": "32", "db_acquire_timeout_ms": "3000"}},
		before: normalLoad, after: normalLoad,
		events: []event{
			deploy(-8*second, gatewayName, "2.9.5", "Add client address to access logs",
				"+\t\"client\", r.Header.Get(\"X-Client\"),"),
			job(0, "backup"),
		},
		evidence: func(v view) [][]string {
			return [][]string{append(slices.Concat(v.logs(ordersName, "nightly backup started", nil), v.logs(ordersName, "nightly backup finished", nil)),
				"M:orders.latency_p99_ms", "M:gateway.latency_p99_ms", "M:orders.latency_p50_ms", "M:gateway.latency_p50_ms",
				"M:orders.error_rate_pct", "M:gateway.error_rate_pct", "M:orders.db_query_p99_ms")}
		},
	},
	{
		id: "inc-06", name: "Refused cancellations keep the connection", service: ordersName, cause: "connection_leak", heldOut: true,
		fix:   incident.Fix{Kind: incident.FixRestart, Service: ordersName, Reason: "Frees the pool for now; the early return in cancel must release its connection."},
		story: "When a customer tries to cancel an order that has already shipped, orders answers early and never returns its database connection. Each refusal takes one more slot until the pool is empty and everything that needs the database fails.",
		rule:  gatewayErrors, past: []incident.Deploy{pastGateway, pastOrders}, pastCfg: []incident.ConfigChange{pastCacheTimeout},
		config: settings{ordersName: {"db_pool_size": "14"}},
		before: normalLoad, after: shippedCancels,
		events: []event{
			customers(0, shippedCancels),
			deploy(3*second, paymentsName, "3.7.4", "Count declines by card brand",
				"+\tdeclines.WithLabel(brand).Inc()"),
		},
		evidence: func(v view) [][]string {
			return [][]string{
				append(v.logs(ordersName, "database unavailable", nil), "M:orders.db_pool_wait_p99_ms", "M:orders.error_rate_pct", "M:gateway.error_rate_pct"),
				append(v.logs(ordersName, "cancel refused", nil), "M:orders.db_pool_in_use"),
			}
		},
	},
	{
		id: "inc-07", name: "Six tries each", service: ordersName, cause: "retry_storm",
		fix:   incident.Fix{Kind: incident.FixSetConfig, Service: ordersName, Key: "payments_max_attempts", Value: "1", Reason: "Lets payments work through its queue; bring retries back with backoff and a budget."},
		also:  []incident.Fix{{Kind: incident.FixSetConfig, Service: ordersName, Key: "payments_max_attempts", Value: "2"}},
		story: "The card provider was slow for a few seconds and recovered. Orders retries each charge up to six times with no pause, so payments was left with several times its normal load, too slow to answer any of it in time. The retries kept it that way.",
		rule:  paymentsSlow, past: []incident.Deploy{pastOrders, pastCache}, pastCfg: []incident.ConfigChange{pastEntries},
		config: settings{
			ordersName:   {"payments_max_attempts": "6", "payments_retry_backoff_ms": "0", "payments_timeout_ms": "500", "access_log_sample": "5"},
			paymentsName: {"cardnet_pool_size": "6", "max_queue": "60", "access_log_sample": "5"},
			gatewayName:  {"access_log_sample": "5", "max_in_flight": "128"},
		},
		before: steadyCheckouts, after: steadyCheckouts,
		events: []event{
			deploy(-6*second, cacheName, "1.6.3", "Log snapshot size in bytes", "+\t\"bytes\", len(b),"),
			provider(0, cardnetMode{ExtraMs: 900}),
			provider(6*second, cardnetMode{}),
		},
		evidence: func(v view) [][]string {
			return [][]string{
				append(v.logs(ordersName, "charge attempt failed, trying again", nil), "M:orders.payments_retries_rps"),
				append(v.logs(paymentsName, "charge refused, queue is full", nil),
					"M:payments.request_rate_rps", "M:payments.queue_depth", "M:payments.cardnet_pool_in_use", "M:payments.latency_p99_ms",
					"M:payments.latency_p50_ms", "M:payments.in_flight", "M:payments.cardnet_latency_p99_ms", "M:payments.cardnet_latency_p50_ms"),
			}
		},
	},
	{
		id: "inc-08", name: "The sale worked too well", service: gatewayName, cause: "traffic_surge", heldOut: true,
		fix: incident.Fix{Kind: incident.FixSetConfig, Service: gatewayName, Key: "max_in_flight", Value: "64", Reason: "Services behind the gateway have room; raise the limit in step with real capacity."},
		also: []incident.Fix{
			{Kind: incident.FixSetConfig, Service: gatewayName, Key: "max_in_flight", Value: "24"},
			{Kind: incident.FixSetConfig, Service: gatewayName, Key: "max_in_flight", Value: "32"},
		},
		story: "A winter sale brought several times the usual number of shoppers. The gateway admits a fixed number of requests at once and turned the rest away. Everything behind it stayed fast.",
		rule:  gatewayErrors, past: []incident.Deploy{pastPayments, pastGateway}, pastCfg: []incident.ConfigChange{pastGwTimeout},
		config: settings{
			gatewayName:  {"max_in_flight": "12", "access_log_sample": "12"},
			ordersName:   {"access_log_sample": "12", "db_pool_size": "16"},
			paymentsName: {"access_log_sample": "12"},
		},
		before: normalLoad.with(func(l *load) { l.rps = 24 }), after: saleLoad,
		events: []event{
			deploy(-8*second, ordersName, "5.2.1", "Trim whitespace in customer notes",
				"-\tnote := in.Note\n+\tnote := strings.TrimSpace(in.Note)"),
			customers(0, saleLoad),
		},
		evidence: func(v view) [][]string {
			return [][]string{
				append(v.logs(gatewayName, "request", func(f map[string]any) bool { return f["referrer"] == "/sale/winter-weekend" }), "M:gateway.request_rate_rps"),
				append(v.logs(gatewayName, "requests rejected at admission", nil),
					"M:gateway.rejected_rps", "M:gateway.in_flight", "M:gateway.in_flight_limit", "M:orders.latency_p99_ms", "M:orders.request_rate_rps"),
			}
		},
	},
	{
		id: "inc-09", name: "The index that never came back", service: ordersName, cause: "slow_query",
		fix:   incident.Fix{Kind: incident.FixRestart, Service: ordersName, Reason: "The startup schema check recreates the missing index."},
		story: "A supplier import dropped an index to load faster, then stopped on a repeated row and never rebuilt it. Order history now reads the whole order_items table for every order it shows.",
		rule:  historySlow, past: []incident.Deploy{pastIndexes, pastGateway}, pastCfg: []incident.ConfigChange{pastEntries},
		orders: 150000, before: historyLoad, after: historyLoad,
		events: []event{
			setConfig(-4*second, cacheName, "ttl_s", "8", "meera"),
			job(0, "import"),
			deploy(4*second, paymentsName, "3.7.4", "Count declines by card brand",
				"+\tdeclines.WithLabel(brand).Inc()"),
		},
		evidence: func(v view) [][]string {
			return [][]string{
				append(v.logs(ordersName, "slow query", nil), "M:orders.db_query_p99_ms"),
				append(slices.Concat(v.logs(ordersName, "supplier import started", nil), v.logs(ordersName, "bulk load prepared", nil), v.logs(ordersName, "supplier import stopped", nil)),
					"M:orders.latency_p99_ms", "M:gateway.latency_p99_ms", "M:orders.cpu_pct", "M:orders.db_pool_in_use", "M:orders.db_pool_wait_p99_ms"),
			}
		},
	},
	{
		id: "inc-10", name: "A missing zero", service: paymentsName, cause: "config_error",
		fix:   incident.Fix{Kind: incident.FixSetConfig, Service: paymentsName, Key: "cardnet_timeout_ms", Value: "800", Reason: "Restores the timeout that fits the provider's normal latency."},
		story: "The timeout for calls to the card provider was changed from 800 ms to 80 ms. The provider normally takes about 110 ms, so payments now gives up on most charges just before they succeed.",
		rule:  gatewayErrors, past: []incident.Deploy{pastCache, pastOrders}, pastCfg: []incident.ConfigChange{pastAPIVersion},
		before: normalLoad, after: normalLoad,
		events: []event{
			deploy(-6*second, paymentsName, "3.7.4", "Count declines by card brand",
				"+\tdeclines.WithLabel(brand).Inc()"),
			setConfig(0, paymentsName, "cardnet_timeout_ms", "80", "rohit"),
		},
		evidence: func(v view) [][]string {
			return [][]string{
				v.changes(paymentsName, "cardnet_timeout_ms"),
				append(slices.Concat(v.logs(paymentsName, "cardnet request failed", timedOut), v.logs(paymentsName, "config reloaded", nil)),
					"M:payments.cardnet_latency_p99_ms", "M:payments.cardnet_latency_p50_ms", "M:payments.cardnet_error_rate_pct", "M:payments.error_rate_pct"),
			}
		},
	},
	{
		id: "inc-11", name: "The card provider is having a bad day", service: cardnetName, cause: "external_dependency", heldOut: true,
		fix:   incident.Fix{Kind: incident.FixNone, Reason: "Outside our control: contact the provider, and tell customers."},
		story: "The card provider became slow and answered many charges with 503. Our release of payments shortly before was harmless. Nothing on our side can cure it.",
		rule:  ordersErrors, past: []incident.Deploy{pastPayments, pastOrders}, pastCfg: []incident.ConfigChange{pastCacheTimeout},
		before: normalLoad, after: normalLoad,
		events: []event{
			deploy(-9*second, paymentsName, "3.7.4", "Count declines by card brand",
				"+\tdeclines.WithLabel(brand).Inc()"),
			provider(0, cardnetMode{ExtraMs: 450, ErrorPct: 60}),
		},
		evidence: func(v view) [][]string {
			return [][]string{
				slices.Concat(v.logs(paymentsName, "cardnet request failed", status(503)), v.logs(paymentsName, "cardnet request failed", timedOut)),
				append(v.logs(ordersName, "checkout failed", nil), "M:payments.cardnet_latency_p99_ms", "M:payments.cardnet_latency_p50_ms",
					"M:payments.cardnet_error_rate_pct", "M:payments.error_rate_pct", "M:payments.latency_p99_ms", "M:orders.error_rate_pct", "M:gateway.error_rate_pct"),
			}
		},
	},
	{
		id: "inc-12", name: "The cache went quiet", service: cacheName, cause: "cache_failure",
		fix:   incident.Fix{Kind: incident.FixRestart, Service: cacheName, Reason: "Starts a fresh command loop; saving must not block it."},
		story: "The catalog cache saves itself to disk on the same loop that answers requests. One save never returned, so the cache stopped answering. Orders waited for it to time out on every product, then read the database instead.",
		rule:  ordersLatency, past: []incident.Deploy{pastCache, pastPayments}, pastCfg: []incident.ConfigChange{pastEntries},
		before: normalLoad, after: normalLoad,
		config: settings{ordersName: {"cache_timeout_ms": "300"}},
		events: []event{
			setConfig(-10*second, ordersName, "db_pool_size", "10", "farah"),
			{0, blockSnapshots},
		},
		evidence: func(v view) [][]string {
			return [][]string{
				append(slices.Concat(v.logs(cacheName, "command loop has not run", nil), v.lastLog(cacheName, "snapshot started")),
					"M:catalog-cache.pending_commands", "M:catalog-cache.error_rate_pct", "M:catalog-cache.hit_rate_pct",
					"M:catalog-cache.latency_p99_ms", "M:catalog-cache.in_flight"),
				append(v.logs(ordersName, "catalog cache unavailable, reading from database", nil),
					"M:orders.cache_hit_rate_pct", "M:orders.latency_p99_ms", "M:gateway.latency_p99_ms"),
			}
		},
	},
}

// blockSnapshots makes the cache's next save wait for ever, as a hung network volume would: its
// file becomes a pipe that nothing reads.
func blockSnapshots(s *Stack) error {
	p := s.proc(cacheName)
	path := filepath.Join(s.opt.DataDir, snapshotFile(p.cmd.Process.Pid))
	tmp := path + ".pipe"
	if err := syscall.Mkfifo(tmp, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
