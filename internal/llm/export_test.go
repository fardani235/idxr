package llm

import (
	"context"
	"sync"
	"time"
)

// SetIdleTimeout changes the idle timeout for a test and returns a function
// that restores it.
func SetIdleTimeout(d time.Duration) (restore func()) {
	old := idleTimeout
	idleTimeout = d
	return func() { idleTimeout = old }
}

// LoopbackControl exposes the dial hook to tests.
var LoopbackControl = loopbackControl

// MaxStreamBytes exposes the stream cap to tests.
const MaxStreamBytes = maxStreamBytes

// ScrubKey and ErrorMessageWithoutKey expose the key removal to tests.
var (
	ScrubKey               = scrubKey
	ErrorMessageWithoutKey = errorMessageWithoutKey
)

// The retry policy, for tests that check it.
const (
	RetryAttempts  = retryAttempts
	RetryBaseDelay = retryBaseDelay
	RetryMaxDelay  = retryMaxDelay
	RetryMaxWait   = retryMaxWait
	MaxRetryAfter  = maxRetryAfter
)

// ParseRetryAfter, Backoff, Retry, and WithRetry expose the retry parts.
var (
	ParseRetryAfter   = parseRetryAfter
	ClassifyTransport = classifyTransport
	Backoff           = backoff
	Retry             = retry
	WithRetry         = withRetry
)

// Waits records the delays a stubbed retry loop was asked to wait for.
type Waits struct {
	mu   sync.Mutex
	list []time.Duration
}

// List returns the delays so far.
func (w *Waits) List() []time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]time.Duration(nil), w.list...)
}

// Total is the sum of the delays so far.
func (w *Waits) Total() time.Duration {
	var sum time.Duration
	for _, d := range w.List() {
		sum += d
	}
	return sum
}

// RecordRetryWaits makes the retry loop record each wait and not sleep, with
// jitter as the fraction of the ceiling that is taken. It returns the record
// and a function that restores the real behaviour.
func RecordRetryWaits(jitter float64) (*Waits, func()) {
	oldJitter, oldSleep := retryJitter, retrySleep
	w := &Waits{}
	retryJitter = func() float64 { return jitter }
	retrySleep = func(ctx context.Context, d time.Duration) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		w.mu.Lock()
		w.list = append(w.list, d)
		w.mu.Unlock()
		return nil
	}
	return w, func() { retryJitter, retrySleep = oldJitter, oldSleep }
}

// SetRetryJitter replaces only the random source, keeping the real waits.
func SetRetryJitter(jitter float64) (restore func()) {
	old := retryJitter
	retryJitter = func() float64 { return jitter }
	return func() { retryJitter = old }
}

// SetNow fixes the clock Retry-After dates are measured against.
func SetNow(at time.Time) (restore func()) {
	old := now
	now = func() time.Time { return at }
	return func() { now = old }
}

// SetContextLookupTimeout changes the bound on the context window lookup for
// a test and returns a function that restores it.
func SetContextLookupTimeout(d time.Duration) (restore func()) {
	old := contextLookupTimeout
	contextLookupTimeout = d
	return func() { contextLookupTimeout = old }
}

// The parts of the token budget, for tests that check them.
const (
	MessageTokens = messageTokens
	PromptMargin  = promptMargin
	HistoryShare  = historyShare
	MaxShowBytes  = maxShowBytes
)

// AnswerReserve, KnownContext, and ContextLength expose the budget parts.
var (
	AnswerReserve = answerReserve
	KnownContext  = knownContext
	ContextLength = contextLength
	SourceBlock   = sourceBlock
)
