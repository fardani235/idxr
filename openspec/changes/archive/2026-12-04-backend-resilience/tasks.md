# Tasks

## 1. Classified errors

- [x] 1.1 Add `ErrorClass` and `*llm.Error` with the operation, the status, the server's delay, and the cause. `postJSON` returns it for a status and for a transport failure, with the key still removed. Classify the statuses and the transport errors as the design lists, and keep a cancelled call a context error. Verify with table tests for every class, and that a 200 with an unreadable body is never retried.
- [x] 1.2 Parse `Retry-After` in seconds and as an HTTP date, with a missing or unreadable value treated as absent. Verify with both forms, a past date, and a junk value.

## 2. The retry loop

- [x] 2.1 Add `withRetry` with 4 attempts, full jitter, a 30 s total wait, the server's delay, the 20 s cap, and a context-aware wait. Put the constants and the random source in one place and replace them in tests. Verify attempts, the jitter bounds, the budget, a long server delay stopping, and a cancel during a wait.
- [x] 2.2 Use it in `postJSON`, rebuilding the body per attempt. Extend the fake server with a failure count, a status, and `Retry-After`. Verify: two 500s then a success; a 429 with a delay; a 401 sent once; the budget ending with the last cause; a cancel during the wait making no further request.

## 3. The chat boundary

- [x] 3.1 Retry a chat attempt only while no token has been delivered, in both the remote and the local client, with the same budget and the server's delay. Verify: a failure before the first token is retried and the answer streams; a failure after a token returns at once with the text so far; a 401 is not retried.

## 4. The embedding batch

- [x] 4.1 Make `embedBatch` the maximum and keep a current size that starts at 32, halves on a too-large rejection down to one, and is kept for the rest of the run; re-fetch the same passages after a shrink. Verify: 413 on 32 then success at 16 and the rest at 16; 413 on one ends embedding with the address and keyword search continues; a count or dimension mismatch is not halved.

## 5. Reporting and verification

- [x] 5.1 Name the attempts in a final failure after a retry, keep the key out of the message, and report nothing for a success after retries. Verify with the fake server: the embedding failure and the chat failure say "after N attempts"; a retried success has no warning; the key never appears.
- [x] 5.2 Add the retry behaviour and the batch adaptation to the README limits, then run `gofmt -l .`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `openspec validate backend-resilience --strict`. Verify all pass.

## 6. Review fixes

- [x] 6.1 Align the specification with the implementation: the permanent transport exceptions, the embedding address rule, the attempt count for one and for many, and the delay named when the server asks for more than the cap.
- [x] 6.2 Point the design decisions at the aligned specification for the transport classes, the retry delay, and the chat failure text.

## Workflow follow-up

- Archive the change after review and after the tasks are complete.
- The next change is W2.1, vector search at scale. Do not add a circuit breaker or a retry setting here.
