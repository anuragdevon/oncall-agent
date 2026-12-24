package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Lease is the right to drive one run. Each new holder gets a higher fence, and every write
// checks it, so a worker that stalled past its expiry can't write after a takeover.
type Lease struct {
	s     *Store
	run   string
	fence int64
	ttl   time.Duration
}

func (l *Lease) Fence() int64 { return l.fence }

// maxLease is longer than any lease in use. One that ends later was written while the clock was wrong.
const maxLease = 10 * time.Minute

// Acquire takes the run if nobody holds it, or if the holder's lease has expired.
func (s *Store) Acquire(ctx context.Context, run string, ttl time.Duration) (*Lease, error) {
	now := s.now()
	l := &Lease{s: s, run: run, ttl: ttl}
	err := s.db.QueryRowContext(ctx, `
		UPDATE runs SET fence = fence + 1, lease_until = ? WHERE id = ? AND (lease_until <= ? OR lease_until > ?)
		RETURNING fence`, now.Add(ttl).UnixNano(), run, now.UnixNano(), now.Add(max(ttl, maxLease)).UnixNano()).Scan(&l.fence)
	if !errors.Is(err, sql.ErrNoRows) {
		return l, err
	}
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM runs WHERE id = ?)`, run).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, run)
	}
	return nil, fmt.Errorf("%w: %s", ErrBusy, run)
}

// AcquireWait retries for up to wait. After a crash the dead worker's lease has to run out first.
func (s *Store) AcquireWait(ctx context.Context, run string, ttl, wait time.Duration) (*Lease, error) {
	deadline := time.Now().Add(wait)
	for {
		l, err := s.Acquire(ctx, run, ttl)
		if !errors.Is(err, ErrBusy) || time.Now().After(deadline) {
			return l, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// Append commits one event, or fails with ErrFenced if the lease has been taken over.
// It ignores cancellation: a commit cut off half way would leave the caller unsure of the journal.
func (l *Lease) Append(ctx context.Context, p Payload) (Event, error) {
	ctx = context.WithoutCancel(ctx)
	var ev Event
	err := l.s.tx(ctx, func(tx *sql.Tx) error {
		if err := l.extend(ctx, tx); err != nil {
			return err
		}
		var err error
		ev, err = l.s.insert(ctx, tx, l.run, l.fence, p)
		return err
	})
	if err != nil {
		return Event{}, fmt.Errorf("journal %s: %w", p.kind(), err)
	}
	l.s.notify(l.run, ev)
	return ev, nil
}

func (l *Lease) renew(ctx context.Context) error {
	return l.s.tx(ctx, func(tx *sql.Tx) error { return l.extend(ctx, tx) })
}

// extend also revives a lease that expired but was never claimed: the unchanged fence proves
// that nobody else has worked on the run.
func (l *Lease) extend(ctx context.Context, tx *sql.Tx) error {
	res, err := tx.ExecContext(ctx, `UPDATE runs SET lease_until = ? WHERE id = ? AND fence = ?`,
		l.s.now().Add(l.ttl).UnixNano(), l.run, l.fence)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrFenced
	}
	return nil
}

// Release lets the next worker in at once. It is a no-op if the lease was already lost.
func (l *Lease) Release(ctx context.Context) error {
	_, err := l.s.db.ExecContext(ctx, `UPDATE runs SET lease_until = 0 WHERE id = ? AND fence = ?`, l.run, l.fence)
	return err
}

// Keep renews the lease until stop is called, and cancels the returned context if it is lost.
func (l *Lease) Keep(ctx context.Context) (_ context.Context, stop func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	var wg sync.WaitGroup
	wg.Go(func() {
		tick := time.NewTicker(l.ttl / 3)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				// Other errors are left to the next tick or Append; only a takeover is final.
				if errors.Is(l.renew(ctx), ErrFenced) {
					cancel(ErrFenced)
					return
				}
			}
		}
	})
	return ctx, func() {
		cancel(nil)
		wg.Wait()
	}
}
