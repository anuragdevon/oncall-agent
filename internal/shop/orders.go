package shop

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const dbFile = "orders.db"

// indexes are ensured at startup. The import job drops the second one while it loads.
var indexes = []struct{ name, ddl string }{
	{"idx_orders_customer", "CREATE INDEX IF NOT EXISTS idx_orders_customer ON orders(customer_id, created_at)"},
	{"idx_order_items_order", "CREATE INDEX IF NOT EXISTS idx_order_items_order ON order_items(order_id)"},
	{"idx_stock_moves_sku", "CREATE INDEX IF NOT EXISTS idx_stock_moves_sku ON stock_moves(sku)"},
}

const historyQuery = `SELECT o.id, o.status, o.total, (SELECT count(*) FROM order_items i WHERE i.order_id = o.id) ` +
	`FROM orders o WHERE o.customer_id = ? ORDER BY o.created_at DESC LIMIT 20`

type checkout struct {
	Customer      int      `json:"customer"`
	SKUs          []string `json:"skus"`
	Qty           int      `json:"qty"`
	Receipt       string   `json:"receipt,omitempty"`
	Promo         string   `json:"promo,omitempty"` // replaced by vouchers; old apps still send it
	ClientVersion string   `json:"client_version"`
}

type product struct {
	SKU   string `json:"sku"`
	Name  string `json:"name"`
	Cents int    `json:"cents"`
	Stock int    `json:"stock"`
}

type orders struct {
	*service
	db                         *sql.DB
	dbWait, dbQuery, cacheHits window
	retries, stockWait         window

	stockMu  sync.Mutex
	reserved map[string]int
}

func openDB(dir string) (*sql.DB, error) {
	return sql.Open("sqlite", "file:"+filepath.Join(dir, dbFile)+
		"?_pragma=journal_mode(WAL)&_pragma=synchronous(OFF)&_pragma=busy_timeout(6000)&_pragma=automatic_index(0)&_txlock=immediate")
}

func newOrders(s *service) error {
	db, err := openDB(s.Dir)
	if err != nil {
		return err
	}
	o := &orders{service: s, db: db, reserved: map[string]int{}}
	if err := o.checkSchema(); err != nil {
		return err
	}
	s.gauge("db_pool_in_use", "connections", func() float64 { return float64(db.Stats().InUse) })
	s.gauge("db_pool_size", "connections", func() float64 { return float64(s.num("db_pool_size")) })
	s.percentile("db_pool_wait_p99_ms", &o.dbWait, .99)
	s.percentile("db_query_p99_ms", &o.dbQuery, .99)
	s.gauges = append(s.gauges, gauge{"cache_hit_rate_pct", "percent", o.cacheHits.mean})
	s.gauge("payments_retries_rps", "rps", func() float64 { return s.perSecond(float64(o.retries.count())) })
	s.percentile("stock_lock_wait_p99_ms", &o.stockWait, .99)

	s.handle("GET /products/{sku}", o.product)
	s.handle("GET /customers/{id}/orders", o.history)
	s.handle("POST /checkout", o.checkout)
	s.handle("POST /orders/{id}/cancel", o.cancel)
	for name, job := range map[string]func(){"import": o.importItems, "reconcile": o.reconcileStock, "backup": o.backup} {
		s.admin.HandleFunc("POST /jobs/"+name, func(http.ResponseWriter, *http.Request) { go job() })
	}
	return nil
}

func (o *orders) checkSchema() error {
	created := 0
	for _, ix := range indexes {
		var n int
		if err := o.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='index' AND name=?", ix.name).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			continue
		}
		if _, err := o.db.Exec(ix.ddl); err != nil {
			return err
		}
		created++
		o.log.info("schema check created a missing index", "index", ix.name)
	}
	o.log.info("schema check done", "indexes", len(indexes), "created", created)
	return nil
}

var errNoConn = errors.New("timed out waiting for a database connection")

// conn takes a connection from the pool. The caller must Close it to give it back.
func (o *orders) conn(ctx context.Context, req string) (*sql.Conn, error) {
	size := o.num("db_pool_size")
	o.db.SetMaxOpenConns(size)
	o.db.SetMaxIdleConns(size)
	ctx, cancel := context.WithTimeout(ctx, o.millis("db_acquire_timeout_ms"))
	defer cancel()
	start := time.Now()
	c, err := o.db.Conn(ctx)
	o.dbWait.add(ms(time.Since(start)))
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			err = errNoConn
		}
		st := o.db.Stats()
		o.log.error("database unavailable", "req", req, "err", err, "in_use", st.InUse, "idle", st.Idle, "size", size)
		return nil, err
	}
	return c, nil
}

// timed records a query's run time, without the time spent waiting for a connection.
func (o *orders) timed(ctx context.Context, c *sql.Conn, req, query string, arg any, run func() error) error {
	start := time.Now()
	err := run()
	took := time.Since(start)
	o.dbQuery.add(ms(took))
	if limit := o.millis("slow_query_ms"); limit > 0 && took > limit {
		o.log.warn("slow query", "req", req, "ms", ms(took), "query", query, "plan", explain(ctx, c, query, arg))
	}
	return err
}

func explain(ctx context.Context, c *sql.Conn, query string, arg any) string {
	rows, err := c.QueryContext(ctx, "EXPLAIN QUERY PLAN "+query, arg)
	if err != nil {
		return ""
	}
	defer rows.Close()
	var steps []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if rows.Scan(&id, &parent, &unused, &detail) == nil {
			steps = append(steps, detail)
		}
	}
	return strings.Join(steps, "; ")
}

func (o *orders) lookup(ctx context.Context, req, sku string) (product, error) {
	var p product
	url := o.Upstreams[cacheName] + "/entries/" + sku
	cctx, cancel := context.WithTimeout(ctx, o.millis("cache_timeout_ms"))
	err := o.call(cctx, "GET", url, req, nil, &p)
	cancel()
	if err == nil {
		o.cacheHits.add(100)
		return p, nil
	}
	o.cacheHits.add(0)
	var ue *upstreamError
	missed := errors.As(err, &ue) && ue.status == 404
	if !missed && o.sampled(req) {
		o.log.warn("catalog cache unavailable, reading from database", "req", req, "sku", sku, "err", err)
	}
	c, err := o.conn(ctx, req)
	if err != nil {
		return p, err
	}
	defer c.Close()
	const q = `SELECT p.sku, p.name, p.price, (SELECT sum(qty) FROM stock_moves m WHERE m.sku = p.sku) FROM products p WHERE p.sku = ?`
	err = o.timed(ctx, c, req, q, sku, func() error {
		return c.QueryRowContext(ctx, q, sku).Scan(&p.SKU, &p.Name, &p.Cents, &p.Stock)
	})
	if err == nil && missed {
		cctx, cancel := context.WithTimeout(ctx, o.millis("cache_timeout_ms"))
		defer cancel()
		o.call(cctx, "PUT", url, req, p, nil)
	}
	return p, err
}

func (o *orders) product(r *http.Request) (int, any) {
	p, err := o.lookup(r.Context(), reqID(r), r.PathValue("sku"))
	if err != nil {
		return failure(err)
	}
	return 200, p
}

func failure(err error) (int, any) {
	if errors.Is(err, sql.ErrNoRows) {
		return 404, map[string]string{"error": "not found"}
	}
	if errors.Is(err, errNoConn) {
		return 503, map[string]string{"error": err.Error()}
	}
	return 500, map[string]string{"error": err.Error()}
}

func (o *orders) history(r *http.Request) (int, any) {
	ctx, req := r.Context(), reqID(r)
	c, err := o.conn(ctx, req)
	if err != nil {
		return failure(err)
	}
	defer c.Close()
	id, _ := strconv.Atoi(r.PathValue("id"))
	type row struct {
		ID     int    `json:"id"`
		Status string `json:"status"`
		Total  int    `json:"total"`
		Items  int    `json:"items"`
	}
	list := []row{}
	err = o.timed(ctx, c, req, historyQuery, id, func() error {
		rows, err := c.QueryContext(ctx, historyQuery, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x row
			if err := rows.Scan(&x.ID, &x.Status, &x.Total, &x.Items); err != nil {
				return err
			}
			list = append(list, x)
		}
		return rows.Err()
	})
	if err != nil {
		return failure(err)
	}
	return 200, list
}

func (o *orders) checkout(r *http.Request) (int, any) {
	ctx, req := r.Context(), reqID(r)
	var in checkout
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		return 400, map[string]string{"error": "bad request"}
	}
	if in.Promo != "" {
		o.log.warn("deprecated request field", "req", req, "field", "promo", "client_version", in.ClientVersion)
	}
	cents := 0
	for _, sku := range in.SKUs {
		p, err := o.lookup(ctx, req, sku)
		if err != nil {
			return failure(err)
		}
		cents += p.Cents * in.Qty
	}
	o.reserve(req, in.SKUs, in.Qty)
	order := "o-" + req
	if err := o.pay(ctx, req, charge{order, in.Customer, cents, in.Receipt}); err != nil {
		var ue *upstreamError
		if errors.As(err, &ue) && ue.status == 402 {
			return 402, map[string]string{"error": "card declined"}
		}
		o.log.error("checkout failed", "req", req, "order", order, "customer", in.Customer, "upstream", paymentsName, "err", err)
		return 502, map[string]string{"error": "payment not completed"}
	}
	c, err := o.conn(ctx, req)
	if err != nil {
		return failure(err)
	}
	defer c.Close()
	const q = "INSERT INTO orders(ref, customer_id, status, total, created_at) VALUES(?, ?, 'paid', ?, ?)"
	var id int64
	start := time.Now()
	res, err := c.ExecContext(ctx, q, order, in.Customer, cents, time.Now().Unix())
	o.dbQuery.add(ms(time.Since(start)))
	if err != nil {
		o.log.error("order not saved", "req", req, "order", order, "err", err)
		return failure(err)
	}
	id, _ = res.LastInsertId()
	if o.sampled(req) {
		o.log.info("order placed", "req", req, "order", order, "customer", in.Customer, "items", len(in.SKUs),
			"total", fmt.Sprintf("%d.%02d", cents/100, cents%100))
	}
	return 201, map[string]any{"order": order, "id": id}
}

// pay charges the card, trying again on any failure that is not a decline.
func (o *orders) pay(ctx context.Context, req string, c charge) error {
	attempts := max(1, o.num("payments_max_attempts"))
	for n := 1; ; n++ {
		actx, cancel := context.WithTimeout(ctx, o.millis("payments_timeout_ms"))
		start := time.Now()
		err := o.call(actx, "POST", o.Upstreams[paymentsName]+"/charges", req, c, nil)
		cancel()
		var ue *upstreamError
		if err == nil || (errors.As(err, &ue) && ue.status < 500) || ctx.Err() != nil {
			return err
		}
		if n == attempts {
			return err
		}
		if o.sampled(req + strconv.Itoa(n)) {
			o.log.warn("charge attempt failed, trying again", "req", req, "attempt", n, "of", attempts, "ms", ms(time.Since(start)), "err", err)
		}
		o.retries.add(1)
		time.Sleep(o.millis("payments_retry_backoff_ms"))
	}
}

func (o *orders) reserve(req string, skus []string, qty int) {
	start := time.Now()
	o.stockMu.Lock()
	wait := time.Since(start)
	for _, sku := range skus {
		o.reserved[sku] += qty
	}
	o.stockMu.Unlock()
	o.stockWait.add(ms(wait))
	if wait > 250*time.Millisecond {
		o.log.warn("stock reservation was slow", "req", req, "ms", ms(time.Since(start)), "wait_ms", ms(wait), "skus", len(skus))
	}
}

// cancel has a real defect: an order that has already shipped returns early, before the connection
// goes back to the pool.
func (o *orders) cancel(r *http.Request) (int, any) {
	ctx, req := r.Context(), reqID(r)
	c, err := o.conn(ctx, req)
	if err != nil {
		return failure(err)
	}
	id := r.PathValue("id")
	var status string
	start := time.Now()
	err = c.QueryRowContext(ctx, "SELECT status FROM orders WHERE id = ?", id).Scan(&status)
	o.dbQuery.add(ms(time.Since(start)))
	if err != nil {
		c.Close()
		return failure(err)
	}
	if status == "shipped" {
		o.log.warn("cancel refused", "req", req, "order_id", id, "order_status", status)
		return 409, map[string]string{"error": "order has shipped"}
	}
	_, err = c.ExecContext(ctx, "UPDATE orders SET status = 'cancelled' WHERE id = ?", id)
	c.Close()
	if err != nil {
		return failure(err)
	}
	return 200, map[string]string{"status": "cancelled"}
}

// importItems loads a supplier file the usual way: drop the index, load, rebuild. The file repeats a
// row, so the load stops and the rebuild is never reached.
func (o *orders) importItems() {
	const rows = 3200
	o.log.info("supplier import started", "file", "returns-week-51.csv", "rows", rows, "table", "order_items")
	if _, err := o.db.Exec("DROP INDEX IF EXISTS idx_order_items_order"); err != nil {
		o.log.warn("supplier import stopped", "err", err)
		return
	}
	o.log.info("bulk load prepared", "table", "order_items", "indexes_dropped", 1)
	loaded, err := o.loadItems(rows)
	if err != nil {
		o.log.warn("supplier import stopped", "rows_read", loaded, "err", err, "action", "rolled back")
		return
	}
	if err := o.checkSchema(); err != nil {
		o.log.warn("supplier import stopped", "err", err)
	}
}

func (o *orders) loadItems(rows int) (int, error) {
	tx, err := o.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var first int
	if err := tx.QueryRow("SELECT max(id)+1 FROM order_items").Scan(&first); err != nil {
		return 0, err
	}
	for i := range rows {
		id := first + i
		if i == 2417 {
			id = first + 2000
		}
		if _, err := tx.Exec("INSERT INTO order_items(id, order_id, sku, qty, price) VALUES(?, ?, ?, -1, 0)", id, 1+i, "sku-01"); err != nil {
			return i, err
		}
	}
	return rows, tx.Commit()
}

// reconcileStock journals every reservation counter to disk, holding the stock lock for a whole
// batch so the numbers in it agree with each other.
func (o *orders) reconcileStock() {
	const items = 48000
	f, err := os.Create(filepath.Join(o.Dir, "stock-journal"))
	if err != nil {
		o.log.warn("stock reconcile stopped", "err", err)
		return
	}
	defer f.Close()
	o.log.info("stock reconcile started", "items", items, "batch", o.num("stock_reconcile_batch"))
	for done, batch := 0, 1; done < items; batch++ {
		if o.get("stock_reconcile_enabled") != "true" {
			o.log.info("stock reconcile paused", "done", done, "items", items)
			return
		}
		n := max(1, o.num("stock_reconcile_batch"))
		o.stockMu.Lock()
		start := time.Now()
		for i := range n {
			fmt.Fprintf(f, "%d %s %d\n", done+i, skuName(i%skuCount), o.reserved[skuName(i%skuCount)])
			if err := f.Sync(); err != nil {
				break
			}
		}
		held := time.Since(start)
		o.stockMu.Unlock()
		done += n
		if batch%5 == 1 {
			o.log.info("stock reconcile progress", "done", done, "items", items, "batch_ms", ms(held))
		}
		time.Sleep(20 * time.Millisecond)
	}
	o.log.info("stock reconcile finished", "items", items)
}

// backup copies the database at a capped rate while holding the write lock, so orders placed
// meanwhile wait for it and then succeed.
func (o *orders) backup() {
	start := time.Now()
	n, err := o.copyDB()
	if err != nil {
		o.log.warn("nightly backup failed", "err", err)
		return
	}
	o.log.info("nightly backup finished", "mb", n>>20, "ms", ms(time.Since(start)))
}

func (o *orders) copyDB() (int64, error) {
	o.log.info("nightly backup started", "rate_mb_s", o.num("backup_rate_mb_s"))
	tx, err := o.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	src, err := os.Open(filepath.Join(o.Dir, dbFile))
	if err != nil {
		return 0, err
	}
	defer src.Close()
	dst, err := os.Create(filepath.Join(o.Dir, "backup.db"))
	if err != nil {
		return 0, err
	}
	defer dst.Close()
	var total int64
	for {
		n, err := io.CopyN(dst, src, 256<<10)
		total += n
		if errors.Is(err, io.EOF) {
			return total, dst.Sync()
		}
		if err != nil {
			return total, err
		}
		rate := int64(max(1, o.num("backup_rate_mb_s"))) << 20
		time.Sleep(time.Duration(n * int64(time.Second) / rate))
	}
}

func readAny(r *http.Request) any {
	var v any
	json.NewDecoder(r.Body).Decode(&v)
	return v
}

const skuCount = 60

func skuName(i int) string { return fmt.Sprintf("sku-%02d", i+1) }

// seedDB creates the shop's history: orders, their items and enough stock movements that reading a
// product from the database costs noticeably more than reading it from the cache.
func seedDB(dir string, orderCount int) error {
	db, err := openDB(dir)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	const upTo = "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < ?) "
	steps := []struct {
		sql  string
		args []any
	}{
		{"CREATE TABLE products(sku TEXT PRIMARY KEY, name TEXT, price INTEGER)", nil},
		{"CREATE TABLE orders(id INTEGER PRIMARY KEY, ref TEXT UNIQUE, customer_id INTEGER, status TEXT, total INTEGER, created_at INTEGER)", nil},
		{"CREATE TABLE order_items(id INTEGER PRIMARY KEY, order_id INTEGER, sku TEXT, qty INTEGER, price INTEGER)", nil},
		{"CREATE TABLE stock_moves(id INTEGER PRIMARY KEY, sku TEXT, qty INTEGER)", nil},
		{upTo + "INSERT INTO products SELECT printf('sku-%02d', i), 'Item ' || i, 900 + (i*i*37) % 55000 FROM n", []any{skuCount}},
		{upTo + "INSERT INTO stock_moves(sku, qty) SELECT printf('sku-%02d', 1 + i % 60), 1 + i % 9 FROM n", []any{60000}},
		{upTo + "INSERT INTO orders(ref, customer_id, status, total, created_at) SELECT 'h-' || i, 1 + i % 1000, " +
			"CASE i % 3 WHEN 0 THEN 'shipped' ELSE 'delivered' END, 1000 + i % 9000, 1760000000 + i*60 FROM n", []any{orderCount}},
		{upTo + "INSERT INTO order_items(order_id, sku, qty, price) SELECT 1 + i % ?, printf('sku-%02d', 1 + i % 60), 1, 1999 FROM n", []any{orderCount * 3, orderCount}},
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, st := range steps {
		if _, err := tx.Exec(st.sql, st.args...); err != nil {
			return fmt.Errorf("seed: %w", err)
		}
	}
	for _, ix := range indexes {
		if _, err := tx.Exec(ix.ddl); err != nil {
			return err
		}
	}
	return tx.Commit()
}
