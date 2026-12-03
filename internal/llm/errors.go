package llm

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The operations a backend error can name.
const (
	opChat       = "chat"
	opEmbeddings = "embeddings"
	opModels     = "models"
)

// ErrorClass says what kind of failure a backend error is, and so whether
// the request may be tried again.
type ErrorClass int

const (
	// Transient is a failure that may pass: no response, or a status that
	// says "later". It is retried.
	Transient ErrorClass = iota + 1
	// Permanent is a failure that the same request will meet again: a bad
	// key, a missing model, a refused redirect, a malformed response.
	Permanent
	// TooLarge is a request the backend rejected for its size (HTTP 413).
	TooLarge
	// Cancelled is a request whose context ended.
	Cancelled
)

func (c ErrorClass) String() string {
	switch c {
	case Transient:
		return "transient"
	case Permanent:
		return "permanent"
	case TooLarge:
		return "too large"
	case Cancelled:
		return "cancelled"
	}
	return "unknown"
}

// Error is a classified backend failure. Its message never holds the API
// key: Err is built from text the key was removed from, and the other fields
// are numbers.
type Error struct {
	Class ErrorClass
	// Op is the operation: "chat", "embeddings", or "models".
	Op string
	// Status is the HTTP status, 0 when there was no response.
	Status int
	// RetryAfter is the delay the server asked for, 0 when it asked for none.
	RetryAfter time.Duration
	// Attempts is how many times the request was sent before this failure
	// was returned. It is set by the retry loop.
	Attempts int
	Err      error
}

// Error is the cause as it always read. After a retry it starts with the
// number of attempts, and a server delay that was too long to wait is named.
func (e *Error) Error() string {
	msg := "the backend failed"
	if e.Err != nil {
		msg = e.Err.Error()
	}
	if e.Class == Transient && e.RetryAfter > retryMaxDelay {
		msg += fmt.Sprintf("; the server asked to wait %s before another try, which is longer than the %s idxr waits",
			seconds(e.RetryAfter), seconds(retryMaxDelay))
	}
	if e.Attempts > 1 {
		msg = fmt.Sprintf("after %d attempts: %s", e.Attempts, msg)
	}
	return msg
}

func (e *Error) Unwrap() error { return e.Err }

func seconds(d time.Duration) string {
	n := int64((d + time.Second - 1) / time.Second)
	if n == 1 {
		return "1 second"
	}
	return strconv.FormatInt(n, 10) + " seconds"
}

// ClassOf is the class of err: the class of the *Error in its chain,
// Cancelled for a context error, and Permanent for anything else, which is
// never retried.
func ClassOf(err error) ErrorClass {
	var be *Error
	switch {
	case err == nil:
		return 0
	case errors.As(err, &be):
		return be.Class
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return Cancelled
	}
	return Permanent
}

// classifyStatus is the class of a response that is not a 200.
func classifyStatus(status int) ErrorClass {
	switch status {
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests,
		http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return Transient
	case http.StatusRequestEntityTooLarge:
		return TooLarge
	}
	return Permanent
}

// Reasons the dial hook refuses a connection. They are decisions, not
// faults, so they are permanent.
var (
	errUnreadableAddress = errors.New("refusing to connect: unreadable address")
	errNotThisMachine    = errors.New("refusing to connect to an address that is not on this machine")
)

// classifyTransport is the class of a failure that produced no response. A
// network fault is transient. A connection this tool refuses to make, and a
// server whose certificate is not trusted, fail the same way every time.
func classifyTransport(err error) ErrorClass {
	if errors.Is(err, errNotThisMachine) || errors.Is(err, errUnreadableAddress) {
		return Permanent
	}
	var (
		verify    *tls.CertificateVerificationError
		authority x509.UnknownAuthorityError
		hostname  x509.HostnameError
		invalid   x509.CertificateInvalidError
	)
	if errors.As(err, &verify) || errors.As(err, &authority) || errors.As(err, &hostname) || errors.As(err, &invalid) {
		return Permanent
	}
	return Transient
}

// timedOut is how a context that passed its deadline is reported. It reads
// as it always did and still matches context.DeadlineExceeded.
type timedOut struct{}

func (timedOut) Error() string        { return "timed out" }
func (timedOut) Timeout() bool        { return true }
func (timedOut) Is(target error) bool { return target == context.DeadlineExceeded }

// contextError is the error for a context that ended: the context's own
// error for a cancellation, so errors.Is(err, context.Canceled) holds, and
// "timed out" for a deadline.
func contextError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return timedOut{}
	}
	return context.Canceled
}

// permanent is a failure in what the backend sent, which a retry would meet
// again.
func permanent(op string, err error) error {
	var be *Error
	if errors.As(err, &be) {
		return err
	}
	return &Error{Class: Permanent, Op: op, Err: err}
}

// malformed is a permanent error for a response that breaks the protocol.
func malformed(op, msg string) error {
	return &Error{Class: Permanent, Op: op, Err: errors.New(msg)}
}

// maxRetryAfter bounds the delay read from a header, so a huge number cannot
// overflow. It is far above the delay that is waited for.
const maxRetryAfter = 365 * 24 * time.Hour

// now is the clock Retry-After dates are measured against. A test replaces it.
var now = time.Now

// parseRetryAfter reads a Retry-After header value: a whole number of
// seconds, or an HTTP date. A missing value, a value that is neither, zero,
// and a date in the past are all reported as 0, which means "no delay asked".
func parseRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 64 {
		return 0
	}
	if allDigits(value) {
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n > int64(maxRetryAfter/time.Second) {
			return maxRetryAfter // only a number out of range fails here
		}
		return time.Duration(n) * time.Second
	}
	at, err := http.ParseTime(value)
	if err != nil {
		return 0
	}
	d := at.Sub(now())
	switch {
	case d <= 0:
		return 0
	case d > maxRetryAfter:
		return maxRetryAfter
	}
	return d
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}
