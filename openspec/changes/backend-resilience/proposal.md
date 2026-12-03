# Proposal

## Why

One transient fault ends work that a retry would finish. A rate limit or a
server error during indexing stops embedding for the run and leaves
keyword-only search; a connection dropped before the first token shows
passages instead of an answer. The embedding batch is fixed at 32, so a batch
the backend rejects as too large fails the same way on every run. The clients
cannot tell a temporary fault from a permanent one, such as a bad key, a
missing model, or a wrong embedding dimension, and a delay the server asks for
is ignored.

## What Changes

- Every backend error is classified: transient, permanent, too large, or
  cancelled.
- A transient request is retried with exponential backoff and full jitter,
  within a bounded number of attempts and a bounded total wait. A permanent
  error is not retried.
- A `Retry-After` delay, in seconds or as a date, is respected up to a cap. A
  longer delay stops the retry, and the failure names the delay.
- The embedding batch starts at 32 at most and shrinks when the backend
  rejects a batch as too large, down to one, for the rest of the run.
- A chat request is retried only before its first token. After text has
  arrived, a failure is reported, as today.
- A cancelled context stops the retries at once.
- A final failure names the attempts and the last cause. A success after
  retries is not reported as a failure. The existing fallbacks stay: keyword
  search when embedding ends, and the ranked passages when the model fails.
- No new configuration and no dependency. The idle timeout, the answer size
  cap, and the stream cap stay as they are.

## Capabilities

### New Capabilities

- `backend-resilience`: how a backend failure is classified, which failures
  are retried and for how long, how the server's retry delay is honoured, how
  the embedding batch adapts to a size rejection, where a chat retry stops,
  and what a final failure reports.

### Modified Capabilities

None. The fallbacks in `corpus-indexing` and `cited-chat` still apply after
the retries; what changes is that a temporary fault is given a chance first.

## Impact

- `internal/llm`: an error class with its status and delay, the retry loop,
  `Retry-After`, and the pre-token boundary in the chat clients.
- `internal/index`: the embedding batch size, which now adapts.
- The fake servers gain failure counts, statuses, and `Retry-After` so the
  behaviour is tested without a real service.
- The doctor's probes inherit the retries inside their existing deadline.
- README: the retry behaviour and the batch adaptation are documented.
