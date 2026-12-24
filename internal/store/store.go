// Package store is the append-only SQLite journal behind every run.
//
// Intent is written before each side effect and the outcome after it, so whatever moment a
// process dies, the journal says what was finished and what was in flight.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrExists   = errors.New("run already exists")
	ErrNotFound = errors.New("run not found")
	ErrBusy     = errors.New("another worker holds this run")
	ErrFenced   = errors.New("lease lost: another worker took over this run")
)

// The triggers make "append-only" a property of the database, not a promise in the code.
// The lease columns on runs are the only mutable state, and nothing is derived from them.
const schema = `
CREATE TABLE IF NOT EXISTS runs (
	id          TEXT PRIMARY KEY,
	created     INTEGER NOT NULL,
	fence       INTEGER NOT NULL DEFAULT 0,
	lease_until INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE TABLE IF NOT EXISTS events (
	run   TEXT NOT NULL REFERENCES runs(id),
	seq   INTEGER NOT NULL,
	at    INTEGER NOT NULL,
	fence INTEGER NOT NULL,
	kind  TEXT NOT NULL,
	data  TEXT NOT NULL,
	PRIMARY KEY (run, seq)
) STRICT, WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS events_no_update BEFORE UPDATE ON events
	BEGIN SELECT RAISE(ABORT, 'the journal is append-only'); END;
CREATE TRIGGER IF NOT EXISTS events_no_delete BEFORE DELETE ON events
	BEGIN SELECT RAISE(ABORT, 'the journal is append-only'); END;
`

type Event struct {
	Seq  int
	At   time.Time
	Data Payload
}

type RunInfo struct {
	ID      string
	Created time.Time
}

type Store struct {
	// OnAppend, if set, is called after each event is committed. Set it before use.
	OnAppend func(run string, e Event)

	db  *sql.DB
	now func() time.Time
}

func Open(path string) (*Store, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// busy_timeout comes first so that switching to WAL also waits its turn.
	q := url.Values{
		"_pragma": {"busy_timeout(10000)", "journal_mode(WAL)", "synchronous(FULL)", "foreign_keys(1)"},
		"_txlock": {"immediate"},
	}
	dsn := url.URL{Scheme: "file", Path: abs, RawQuery: q.Encode()}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(schema)
	// Turning on WAL in a new file can fail at once, despite the timeout, if others do it too.
	for try := 0; try < 100 && err != nil && strings.Contains(err.Error(), "SQLITE_BUSY"); try++ {
		time.Sleep(50 * time.Millisecond)
		_, err = db.Exec(schema)
	}
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("open journal %s: %w", path, err)
	}
	return &Store{db: db, now: time.Now}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) tx(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Create adds a run together with its first event, so a run never exists half made.
func (s *Store) Create(ctx context.Context, run string, first Started) error {
	var ev Event
	err := s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO runs (id, created) VALUES (?, ?) ON CONFLICT DO NOTHING`,
			run, s.now().UnixNano())
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return fmt.Errorf("%w: %s", ErrExists, run)
		}
		ev, err = s.insert(ctx, tx, run, 0, first)
		return err
	})
	if err == nil {
		s.notify(run, ev)
	}
	return err
}

func (s *Store) insert(ctx context.Context, tx *sql.Tx, run string, fence int64, p Payload) (Event, error) {
	data, err := encode(p)
	if err != nil {
		return Event{}, err
	}
	// Hand back what a later reader will see, not what was passed in: encoding can change bytes,
	// and a live run must not know anything that a resumed one won't.
	ev := Event{At: time.Unix(0, s.now().UnixNano())}
	if ev.Data, err = decode(p.kind(), data); err != nil {
		return Event{}, err
	}
	err = tx.QueryRowContext(ctx, `
		INSERT INTO events (run, seq, at, fence, kind, data)
		SELECT ?1, COALESCE(MAX(seq), 0) + 1, ?2, ?3, ?4, ?5 FROM events WHERE run = ?1
		RETURNING seq`, run, ev.At.UnixNano(), fence, p.kind(), string(data)).Scan(&ev.Seq)
	return ev, err
}

func (s *Store) notify(run string, e Event) {
	if s.OnAppend != nil {
		s.OnAppend(run, e)
	}
}

// Events returns the whole journal of a run, oldest first.
func (s *Store) Events(ctx context.Context, run string) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seq, at, kind, data FROM events WHERE run = ? ORDER BY seq`, run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var at int64
		var kind, data string
		if err := rows.Scan(&e.Seq, &at, &kind, &data); err != nil {
			return nil, err
		}
		e.At = time.Unix(0, at)
		if e.Data, err = decode(kind, []byte(data)); err != nil {
			return nil, fmt.Errorf("run %s event %d: %w", run, e.Seq, err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, run)
	}
	return out, nil
}

// Runs lists every run, newest first.
func (s *Store) Runs(ctx context.Context) ([]RunInfo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, created FROM runs ORDER BY created DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunInfo
	for rows.Next() {
		var r RunInfo
		var at int64
		if err := rows.Scan(&r.ID, &at); err != nil {
			return nil, err
		}
		r.Created = time.Unix(0, at)
		out = append(out, r)
	}
	return out, rows.Err()
}
