package watch

import (
	"context"
	"time"
)

// The schedule of a watch. They are not settings; Loop takes them as fields
// so a test can shorten them.
const (
	// Debounce is the quiet time after the last change before a run starts.
	Debounce = 500 * time.Millisecond
	// Period is the longest time between two runs. A run starts when it has
	// passed with no other run, whatever the notifications said, so a change
	// they missed is still picked up.
	Period = 5 * time.Minute
)

// Loop schedules the runs of a watch: one when it starts, one after each
// burst of changes has been quiet for Debounce, and one when Period has
// passed since the last run. Runs never overlap: Run is called on the
// goroutine of Serve, and changes that arrive during a run cause exactly
// one more run after it.
type Loop struct {
	Debounce time.Duration
	Period   time.Duration
	// Changes signals a change; nil when nothing is watched and only the
	// periodic runs happen.
	Changes <-chan struct{}
	// Warnings carries the watcher's warnings, and Warn shows one. Warn is
	// called on the goroutine of Serve, never during a run.
	Warnings <-chan string
	Warn     func(string)
	// Run brings the index up to date. It is given the context of Serve and
	// must return when it is cancelled.
	Run func(ctx context.Context)
	// Periodic is called after each periodic run, so the watcher can walk
	// the folder again for watches it lost. It may be nil.
	Periodic func()
}

// Serve runs the first run and then the scheduled ones until ctx is
// cancelled. It returns only then, after the active run has returned, and
// never starts a run once ctx is cancelled.
func (l *Loop) Serve(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	l.Run(ctx)

	debounce := time.NewTimer(l.Debounce)
	debounce.Stop()
	defer debounce.Stop()
	period := time.NewTimer(l.Period)
	defer period.Stop()

	// pending says a change is waiting for the debounce timer; owed says the
	// period passed during a run, so the run that follows counts as the
	// periodic one.
	pending, owed := false, false
	run := func(periodic bool) {
		pending = false
		debounce.Stop()
		l.Run(ctx)
		if ctx.Err() != nil {
			return
		}
		// The period passed while the run was busy: one more run follows,
		// after the same quiet time as a change.
		select {
		case <-period.C:
			owed, pending = true, true
			debounce.Reset(l.Debounce)
		default:
		}
		period.Reset(l.Period)
		if periodic && l.Periodic != nil {
			l.Periodic()
		}
	}
	for {
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case text := <-l.Warnings:
			if l.Warn != nil {
				l.Warn(text)
			}
		case <-l.Changes:
			pending = true
			debounce.Reset(l.Debounce)
		case <-debounce.C:
			if !pending || ctx.Err() != nil {
				continue
			}
			periodic := owed
			owed = false
			run(periodic)
		case <-period.C:
			if ctx.Err() != nil {
				return
			}
			owed = false
			run(true)
		}
	}
}
