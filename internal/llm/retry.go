package llm

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/http"
	"time"
)

// The retry policy. Every number that decides how long a failing request is
// pursued is here.
const (
	// retryAttempts is how many times a request is sent: once, and three
	// retries.
	retryAttempts = 4
	// retryBaseDelay is the ceiling of the first wait; each later ceiling is
	// twice the one before.
	retryBaseDelay = 500 * time.Millisecond
	// retryMaxDelay caps one wait. A server that asks for more is not waited
	// for at all.
	retryMaxDelay = 20 * time.Second
	// retryMaxWait caps the waits of one request added together.
	retryMaxWait = 30 * time.Second
)

// The parts of the retry loop a test replaces so that it does not wait.
var (
	// retryJitter returns a number in [0, 1) that scales a wait. It only
	// spreads retries out, so it does not need to be unpredictable.
	retryJitter = rand.Float64
	// retrySleep waits for d, or returns the context's error when ctx ends
	// first.
	retrySleep = sleep
)

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// StubRetryWaits makes the retry loop wait for no time and take the longest
// jittered delay, and returns a function that restores the real behaviour.
// It exists for the tests of the packages that use this one, which exercise
// failing backends and must not sleep; nothing in the program calls it, and
// no setting or environment variable reaches it.
func StubRetryWaits() (restore func()) {
	oldJitter, oldSleep := retryJitter, retrySleep
	retryJitter = func() float64 { return 1 }
	retrySleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	return func() { retryJitter, retrySleep = oldJitter, oldSleep }
}

// backoff is the wait after failed attempt n (from 1): full jitter between
// zero and min(retryMaxDelay, retryBaseDelay * 2^(n-1)).
func backoff(n int) time.Duration {
	ceiling := retryMaxDelay
	if shift := n - 1; shift >= 0 && shift < 16 {
		if c := retryBaseDelay << shift; c < ceiling {
			ceiling = c
		}
	}
	d := time.Duration(retryJitter() * float64(ceiling))
	return min(max(d, 0), ceiling)
}

// retry runs attempt until it succeeds, fails in a way that is not worth
// repeating, or the budget is spent. Only a transient *Error is retried, and
// only while again, when given, still allows it. The error that is returned
// carries the number of attempts made.
//
// A wait is never started when it would pass the total budget or the
// caller's deadline: the last failure is more use to the caller than a wait
// that ends in "timed out". A context that ends stops the loop at once, and
// its error is what is returned.
func retry(ctx context.Context, attempt func(context.Context) error, again func() bool) error {
	var waited time.Duration
	for n := 1; ; n++ {
		if err := ctx.Err(); err != nil {
			return contextError(err)
		}
		err := attempt(ctx)
		if err == nil {
			return nil
		}
		var be *Error
		if !errors.As(err, &be) {
			return err
		}
		be.Attempts = n
		if be.Class != Transient || n >= retryAttempts || (again != nil && !again()) {
			return err
		}
		delay := backoff(n)
		if be.RetryAfter > 0 {
			if be.RetryAfter > retryMaxDelay {
				return err // the message names the delay
			}
			delay = be.RetryAfter
		}
		if waited+delay > retryMaxWait {
			return err
		}
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= delay {
			return err
		}
		if werr := retrySleep(ctx, delay); werr != nil {
			return contextError(werr)
		}
		waited += delay
	}
}

// withRetry sends a request until it gets a response worth returning. send
// makes one attempt and returns a *Error for a failure.
func withRetry(ctx context.Context, send func(context.Context) (*http.Response, error)) (*http.Response, error) {
	var resp *http.Response
	err := retry(ctx, func(ctx context.Context) error {
		var err error
		resp, err = send(ctx)
		return err
	}, nil)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// retryStream runs one chat attempt after another while no text has been
// delivered. attempt sends the request and reads the stream, passing each
// piece of text to the function it is given. Once text has reached onToken a
// failure is final: the text is on the screen, and a second attempt would
// write the answer again from its start. The request and the stream share
// one retry budget.
func retryStream(ctx context.Context, onToken func(string), attempt func(ctx context.Context, emit func(string)) error) error {
	delivered := false
	emit := func(token string) {
		delivered = true
		onToken(token)
	}
	return retry(ctx,
		func(ctx context.Context) error { return attempt(ctx, emit) },
		func() bool { return !delivered })
}
