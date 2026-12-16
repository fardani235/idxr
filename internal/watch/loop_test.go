package watch

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// recorder is a Run that counts runs, checks they never overlap, and can be
// held part way.
type recorder struct {
	mu      sync.Mutex
	runs    int
	active  atomic.Int32
	overlap atomic.Bool
	started chan int      // receives the number of each run as it starts
	hold    chan struct{} // when set, each run waits for a value or ctx
}

func newRecorder() *recorder { return &recorder{started: make(chan int, 64)} }

func (r *recorder) run(ctx context.Context) {
	if r.active.Add(1) > 1 {
		r.overlap.Store(true)
	}
	defer r.active.Add(-1)
	r.mu.Lock()
	r.runs++
	n := r.runs
	hold := r.hold
	r.mu.Unlock()
	r.started <- n
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
		}
	}
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runs
}

func (r *recorder) wait(t *testing.T, n int) {
	t.Helper()
	select {
	case got := <-r.started:
		if got != n {
			t.Fatalf("run %d started, want %d", got, n)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("run %d did not start", n)
	}
}

func (r *recorder) none(t *testing.T, within time.Duration) {
	t.Helper()
	select {
	case got := <-r.started:
		t.Fatalf("run %d started", got)
	case <-time.After(within):
	}
}

func serve(t *testing.T, l *Loop) (cancel func()) {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		l.Serve(ctx)
		close(done)
	}()
	return func() {
		stop()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("Serve did not return")
		}
	}
}

func TestLoopInitialRunAndBurst(t *testing.T) {
	r := newRecorder()
	changes := make(chan struct{}, 1)
	l := &Loop{Debounce: 50 * time.Millisecond, Period: time.Hour, Changes: changes, Run: r.run}
	stop := serve(t, l)
	defer stop()
	r.wait(t, 1)
	r.none(t, 100*time.Millisecond)

	// A burst: each change restarts the quiet time; one run follows.
	var last time.Time
	for i := range 5 {
		if i > 0 {
			time.Sleep(20 * time.Millisecond)
		}
		last = time.Now()
		changes <- struct{}{}
	}
	r.wait(t, 2)
	if since := time.Since(last); since < 50*time.Millisecond {
		t.Fatalf("the run started %v after the last change, before the quiet time", since)
	}
	r.none(t, 150*time.Millisecond)
	if r.overlap.Load() {
		t.Fatal("runs overlapped")
	}
}

func TestLoopChangeDuringARunCausesOneMore(t *testing.T) {
	r := newRecorder()
	r.hold = make(chan struct{})
	changes := make(chan struct{}, 1)
	l := &Loop{Debounce: 20 * time.Millisecond, Period: time.Hour, Changes: changes, Run: r.run}
	stop := serve(t, l)
	defer stop()
	r.wait(t, 1) // held
	for range 3 {
		select {
		case changes <- struct{}{}:
		default:
		}
	}
	r.none(t, 100*time.Millisecond) // no second run while the first is active
	r.hold <- struct{}{}
	r.wait(t, 2) // exactly one follows
	r.hold <- struct{}{}
	r.none(t, 150*time.Millisecond)
	if r.overlap.Load() {
		t.Fatal("runs overlapped")
	}
}

func TestLoopPeriodicRunAndRescan(t *testing.T) {
	r := newRecorder()
	var periodic atomic.Int32
	l := &Loop{Debounce: 10 * time.Millisecond, Period: 80 * time.Millisecond, Run: r.run,
		Periodic: func() { periodic.Add(1) }}
	// No watcher: Changes is nil and only the periodic runs happen.
	stop := serve(t, l)
	defer stop()
	r.wait(t, 1)
	r.wait(t, 2)
	r.wait(t, 3)
	r.wait(t, 4) // the hook of run 3 has run before run 4 starts
	stop()
	if periodic.Load() < 2 {
		t.Fatalf("the watcher was asked to walk again %d times", periodic.Load())
	}
}

func TestLoopPeriodDuringARunIsOwed(t *testing.T) {
	r := newRecorder()
	r.hold = make(chan struct{})
	var periodic atomic.Int32
	l := &Loop{Debounce: 10 * time.Millisecond, Period: 50 * time.Millisecond, Run: r.run,
		Periodic: func() { periodic.Add(1) }}
	stop := serve(t, l)
	defer stop()
	r.wait(t, 1)
	r.hold <- struct{}{}
	r.wait(t, 2) // the first periodic run, held past another period
	time.Sleep(120 * time.Millisecond)
	r.hold <- struct{}{}
	// The period passed during the run: one run follows soon, and counts as
	// the periodic one.
	r.wait(t, 3)
	time.Sleep(20 * time.Millisecond)
	if p := periodic.Load(); p < 1 {
		t.Fatalf("periodic %d", p)
	}
	r.hold <- struct{}{}
}

func TestLoopWarningsAreShownBetweenRuns(t *testing.T) {
	r := newRecorder()
	r.hold = make(chan struct{})
	warnings := make(chan string, 4)
	var mu sync.Mutex
	var shown []string
	busy := atomic.Bool{}
	l := &Loop{Debounce: 10 * time.Millisecond, Period: time.Hour, Warnings: warnings,
		Warn: func(s string) {
			if busy.Load() {
				t.Error("a warning was shown during a run")
			}
			mu.Lock()
			shown = append(shown, s)
			mu.Unlock()
		},
		Run: func(ctx context.Context) { busy.Store(true); defer busy.Store(false); r.run(ctx) }}
	stop := serve(t, l)
	defer stop()
	r.wait(t, 1)
	warnings <- "w1"
	time.Sleep(30 * time.Millisecond)
	r.hold <- struct{}{}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(shown)
		mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the warning was not shown")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestLoopStops(t *testing.T) {
	// Cancelled before the start: no run at all.
	r := newRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	(&Loop{Debounce: time.Millisecond, Period: time.Millisecond, Run: r.run}).Serve(ctx)
	if r.count() != 0 {
		t.Fatal("a run started after the cancel")
	}

	// Cancelled during a run: Serve waits for it, and no queued run starts.
	r = newRecorder()
	r.hold = make(chan struct{})
	changes := make(chan struct{}, 1)
	stop := serve(t, &Loop{Debounce: time.Millisecond, Period: time.Millisecond, Changes: changes, Run: r.run})
	r.wait(t, 1)
	changes <- struct{}{}
	stop() // returns only after the held run saw the cancel
	if r.active.Load() != 0 {
		t.Fatal("Serve returned during a run")
	}
	time.Sleep(20 * time.Millisecond)
	if r.count() != 1 {
		t.Fatalf("%d runs", r.count())
	}

	// Cancelled while idle.
	r = newRecorder()
	stop = serve(t, &Loop{Debounce: time.Millisecond, Period: time.Hour, Changes: make(chan struct{}), Run: r.run})
	r.wait(t, 1)
	stop()
	if r.count() != 1 {
		t.Fatalf("%d runs", r.count())
	}
}
