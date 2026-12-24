package store

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func openTest(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func newRun(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "journal with space?.db")
	s := openTest(t, path)
	if err := s.Create(t.Context(), "r1", Started{Model: "m"}); err != nil {
		t.Fatal(err)
	}
	return s, path
}

func TestDurabilityPragmasAreOn(t *testing.T) {
	s, _ := newRun(t)
	var mode string
	var sync, busy int
	if err := s.db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow("PRAGMA synchronous").Scan(&sync); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow("PRAGMA busy_timeout").Scan(&busy); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" || sync != 2 || busy < 1000 {
		t.Fatalf("journal_mode=%s synchronous=%d busy_timeout=%d", mode, sync, busy)
	}
}

func TestEventsSurviveReopenInOrder(t *testing.T) {
	s, path := newRun(t)
	l, err := s.Acquire(t.Context(), "r1", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for turn := 1; turn <= 3; turn++ {
		if _, err := l.Append(t.Context(), ModelIntent{Turn: turn}); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()

	events, err := openTest(t, path).Events(t.Context(), "r1")
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 4 {
		t.Fatalf("got %d events, want 4", len(events))
	}
	if st, ok := events[0].Data.(Started); !ok || st.Model != "m" {
		t.Fatalf("first event = %#v", events[0])
	}
	for i, e := range events[1:] {
		if e.Seq != i+2 || e.Data.(ModelIntent).Turn != i+1 {
			t.Fatalf("event %d = %#v", i+1, e)
		}
	}
}

func TestJournalRefusesUpdateAndDelete(t *testing.T) {
	s, _ := newRun(t)
	for _, q := range []string{"UPDATE events SET data = '{}'", "DELETE FROM events"} {
		if _, err := s.db.Exec(q); err == nil {
			t.Errorf("%q succeeded on an append-only journal", q)
		}
	}
}

func TestCreateTwiceAndUnknownRun(t *testing.T) {
	s, _ := newRun(t)
	if err := s.Create(t.Context(), "r1", Started{}); !errors.Is(err, ErrExists) {
		t.Errorf("second Create: %v", err)
	}
	if _, err := s.Events(t.Context(), "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Events of unknown run: %v", err)
	}
	if _, err := s.Acquire(t.Context(), "nope", time.Minute); !errors.Is(err, ErrNotFound) {
		t.Errorf("Acquire of unknown run: %v", err)
	}
}

func TestLeaseExcludesOthersUntilReleased(t *testing.T) {
	s, path := newRun(t)
	other := openTest(t, path)
	l, err := s.Acquire(t.Context(), "r1", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Acquire(t.Context(), "r1", time.Minute); !errors.Is(err, ErrBusy) {
		t.Fatalf("second worker: %v, want ErrBusy", err)
	}
	if err := l.Release(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Acquire(t.Context(), "r1", time.Minute); err != nil {
		t.Fatalf("after release: %v", err)
	}
}

func TestExpiredWorkerIsFencedOff(t *testing.T) {
	s, path := newRun(t)
	other := openTest(t, path)
	old, err := s.Acquire(t.Context(), "r1", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	other.now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	next, err := other.Acquire(t.Context(), "r1", time.Minute)
	if err != nil {
		t.Fatalf("takeover after expiry: %v", err)
	}
	if next.Fence() <= old.Fence() {
		t.Fatalf("fence did not grow: %d then %d", old.Fence(), next.Fence())
	}
	if _, err := old.Append(t.Context(), ModelIntent{Turn: 1}); !errors.Is(err, ErrFenced) {
		t.Errorf("zombie append: %v, want ErrFenced", err)
	}
	if err := old.renew(t.Context()); !errors.Is(err, ErrFenced) {
		t.Errorf("zombie renew: %v, want ErrFenced", err)
	}
	if err := old.Release(t.Context()); err != nil {
		t.Errorf("zombie release: %v", err)
	}
	if _, err := next.Append(t.Context(), ModelIntent{Turn: 1}); err != nil {
		t.Errorf("new holder lost its lease to the zombie's release: %v", err)
	}
}

func TestKeepCancelsWorkWhenTheLeaseIsTaken(t *testing.T) {
	s, path := newRun(t)
	other := openTest(t, path)
	l, err := s.Acquire(t.Context(), "r1", 60*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := l.Keep(t.Context())
	defer stop()
	other.now = func() time.Time { return time.Now().Add(time.Hour) }
	if _, err := other.Acquire(t.Context(), "r1", time.Minute); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("work was not cancelled")
	}
}

func TestKeepHoldsTheLeasePastItsTTL(t *testing.T) {
	s, path := newRun(t)
	other := openTest(t, path)
	l, err := s.Acquire(t.Context(), "r1", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, stop := l.Keep(t.Context())
	defer stop()
	time.Sleep(1500 * time.Millisecond)
	if _, err := other.Acquire(t.Context(), "r1", time.Second); !errors.Is(err, ErrBusy) {
		t.Fatalf("lease lapsed while held: %v", err)
	}
}

func TestOnlyOneOfManyWinsTheLease(t *testing.T) {
	_, path := newRun(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for range 8 {
		s := openTest(t, path)
		wg.Go(func() {
			_, err := s.Acquire(t.Context(), "r1", time.Minute)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				won++
			} else if !errors.Is(err, ErrBusy) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if won != 1 {
		t.Fatalf("%d workers hold the lease", won)
	}
}

func TestAcquireWaitTakesOverAfterExpiry(t *testing.T) {
	s, path := newRun(t)
	if _, err := s.Acquire(t.Context(), "r1", 150*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	other := openTest(t, path)
	if _, err := other.AcquireWait(t.Context(), "r1", time.Minute, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AcquireWait(t.Context(), "r1", time.Minute, 50*time.Millisecond); !errors.Is(err, ErrBusy) {
		t.Fatalf("got %v, want ErrBusy", err)
	}
}
