# Design

## Context

See `proposal.md` for motivation. Today:

- `internal/llm/llm.go` has `postJSON`, which builds one request from a JSON
  body, sends it, reads at most 4 KiB of an error body, removes the API key
  from it, and returns a plain error. Transport errors go through
  `cleanNetError`, which shortens them. Nothing is classified and nothing is
  retried. A `Retry-After` header is ignored.
- The clients share that function, so a chat request, an embedding batch, a
  model list, and the doctor's checks all fail in one attempt.
- The timeouts are: dial 10 s, TLS 10 s, response headers 5 min, an idle body
  5 min, an answer cap of 512 KiB, a stream cap of 32 MiB, and a line cap of
  1 MiB. They are unchanged by this design.
- `internal/index/indexer.go` embeds `embedBatch` (32) passages at a time. On
  any backend error, or a count or dimension mismatch, it sets
  `Summary.EmbedError` with the backend address and stops embedding; keyword
  search continues.
- A chat stream error reaches `internal/ask`, which reports `ModelFailed`
  (passages shown) or an early end (partial answer kept). It is never retried.
- The doctor's probes run under a 3-second context.

## Goals / Non-Goals

**Goals:**

- A temporary fault is retried and usually disappears from the user's view.
- A permanent fault fails once, with the same clear message as today.
- The server's own retry delay is obeyed within a safe cap.
- A batch the backend cannot accept does not end embedding for the run.
- Every wait is bounded, and cancellation is immediate.

**Non-Goals:**

- A circuit breaker, a retry budget shared across a run, or a persisted
  attempt count.
- A retry configuration key or flag.
- Retrying a chat stream after text has arrived.
- Changing the fallbacks, the timeouts, or the size caps.
- Retrying a wrong dimension or a missing model: those are permanent.

## Decisions

### A classified error type

```go
type ErrorClass int

const (
	Transient ErrorClass = iota + 1
	Permanent
	TooLarge
	Cancelled
)

type Error struct {
	Class      ErrorClass
	Op         string        // "chat", "embeddings", "models"
	Status     int           // HTTP status, 0 for a transport failure
	RetryAfter time.Duration // the server's delay, 0 when absent
	Err        error
}

func (e *Error) Error() string
func (e *Error) Unwrap() error
```

`postJSON` returns `*Error` for a status and for a transport failure, with the
message scrubbed exactly as today. The classes:

| Class | When |
|---|---|
| Transient | a transport failure before a response, HTTP 408, 425, 429, 500, 502, 503, 504 |
| TooLarge | HTTP 413 |
| Permanent | another status, a redirect (already refused), a malformed response, a missing model, an invalid key, a wrong dimension |
| Cancelled | the context ended, reported as the context error |

`errors.Is(err, context.Canceled)` keeps working: a cancelled call returns the
context error, not a wrapped one. A 200 whose body cannot be decoded is never
retried, because the retry sits around the request and not around the decode.

### A bounded retry loop in `postJSON`

The request body is marshaled once and rebuilt on every attempt. `postJSON`
calls one helper:

```go
func withRetry(ctx context.Context, send func(context.Context) (*http.Response, error)) (*http.Response, error)
```

- It retries only a `*Error` whose class is Transient.
- Attempts: 4 (the first try and 3 retries).
- Delay: full jitter between zero and `min(20 s, 500 ms * 2^(attempt-1))`.
- Total waiting: 30 s. When the next wait would pass it, the loop stops.
- A `Retry-After` response replaces the jittered delay with the server's
  delay. If that delay is above 20 s, the loop stops at once and the failure
  says the server asked for it.
- Every wait is a timer with the caller's context, so a cancel ends it.

The delays and the random source are package variables so a test replaces
them and does not wait. The values themselves are constants in one place.

### Where the retry applies

Because the retry is inside `postJSON`, it covers the chat request headers,
the embedding batches, the model lists, and the doctor's checks without a
change in each caller. A streaming body that fails after the headers is not
retried there; see the chat boundary below.

### The chat boundary

The chat clients add one wrapper around a whole stream attempt:

```go
func (c *remoteChat) Stream(ctx, messages, onToken) error
// attempts the request and stream; retries only while delivered == 0
```

- A transient failure before the first token is retried within the same
  budget and the same `Retry-After` rule.
- Once `onToken` has been called, a failure is returned. The text so far is
  what the user sees; a retry would duplicate it.
- A permanent failure is returned at once.
- The local client gets the same wrapper.

The answer-size budget is per attempt, so a retried attempt starts with a
fresh budget; the returned text is one stream either way.

### The embedding batch adapts

`embedBatch` becomes the maximum, `maxEmbedBatch = 32`, and the embed loop
keeps a current size:

- Start at 32.
- On a `*llm.Error` with class TooLarge and a batched size above 1, halve the
  size (down to 1) and fetch the same pending passages again; nothing is
  marked done.
- The smaller size is kept for the rest of the run.
- A TooLarge for a single passage is a permanent failure: `EmbedError` is set
  once with the backend address and the run continues with keyword search.
- A count or dimension mismatch stays permanent and is not adapted: it is not
  a size problem.

Only HTTP 413 is TooLarge. A local Ollama that rejects a batch with a 500 is
transient, so it is retried by `postJSON`, not halved; that is a deliberate
limit of this change.

### What a final failure says

- One attempt: the message is what it is today.
- More than one: the message starts with "after N attempts" and then the last
  cause, still with the backend address where the caller already adds it.
- A success after retries produces no note; the run reports the same success
  as before.
- The key scrub happens before the count is added, so the count never brings
  text back.

### Time and cancellation

The retry waits are added to the existing timeouts, not instead of them. The
doctor's probe context (3 s) bounds a retry it triggers; a chat is bounded by
the run's context and the idle timeout. Cancellation at any point returns the
context error, and no further request is made.

## Risks / Trade-offs

- A failing run takes longer: at most three waits, 30 s in total, per request.
  A run with many failing files could repeat that; the fallback still ends the
  work after the first final failure, as today.
- A retried chat request may be billed twice by the endpoint. Nothing is shown
  twice, because a retry happens only before the first token.
- Keeping a halved batch for the rest of the run costs throughput after one
  size rejection. Recovering upward was rejected: it would thrash against a
  limit that is not visible.
- The retry constants are guesses. They are in one place and covered by tests
  with a replaced clock.
- A server that asks for a delay above the cap is not obeyed. The failure says
  so, so the user can wait and run again.

## Migration Plan

None. No configuration, index, or file format changes.

## Open Questions

None that change this design. A circuit breaker and a cross-run retry budget
are deliberately left out.
