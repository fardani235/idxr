# backend-resilience Specification

## Purpose

Defines how a backend failure is classified, which failures are retried and
for how long, how the server's retry delay is honoured, how the embedding
batch adapts to a size rejection, where a chat retry stops, and what a final
failure reports.

## Requirements

### Requirement: Backend errors are classified

A backend error SHALL be classified as transient, permanent, too large, or
cancelled. A network failure that may pass, a timeout, and HTTP 408, 425, 429,
500, 502, 503, and 504 SHALL be transient. Another status, a redirect, a
malformed response, a missing model, an invalid key, a wrong embedding
dimension, a certificate that does not verify, and a connection the tool
refuses to make SHALL be permanent. A request rejected as too large SHALL be
too large. A cancelled context SHALL be cancelled.

#### Scenario: A rate limit is transient

- **WHEN** a request answers HTTP 429 or 503
- **THEN** the error is transient and the request is eligible for a retry

#### Scenario: A bad key is permanent

- **WHEN** a request answers HTTP 401
- **THEN** the error is permanent and the request is not retried

#### Scenario: A certificate that does not verify is permanent

- **WHEN** the server's certificate cannot be verified
- **THEN** the error is permanent and the request is not sent again

#### Scenario: An unreadable response is permanent

- **WHEN** a successful response cannot be decoded
- **THEN** the error is permanent and the request is not retried

### Requirement: Transient errors are retried within a budget

A transient request SHALL be retried with exponential backoff and full jitter,
within a bounded number of attempts and a bounded total wait. A permanent
error SHALL NOT be retried, and a cancelled context SHALL stop the retries at
once.

#### Scenario: A temporary fault is survived

- **WHEN** a request fails twice with HTTP 500 and then succeeds
- **THEN** the run completes and the temporary failures are not reported as a
  failure

#### Scenario: A permanent fault is not repeated

- **WHEN** a request answers HTTP 401
- **THEN** exactly one request is made

#### Scenario: Cancellation stops the retries

- **WHEN** the context is cancelled while a retry waits
- **THEN** no further request is made and the context error is returned

#### Scenario: The budget is bounded

- **WHEN** the attempts or the total wait are used up
- **THEN** the last error is returned as a final failure

### Requirement: The server's retry delay is honoured

When a retryable response carries `Retry-After`, in seconds or as an HTTP
date, the retry SHALL wait at least that delay, up to a cap. A delay above the
cap SHALL stop the retry, and the failure SHALL name the delay it would not
wait for: the server's value, or the cap when the server asked for more.

#### Scenario: A short delay is waited

- **WHEN** a 429 carries `Retry-After: 2`
- **THEN** the retry waits at least two seconds before it is sent

#### Scenario: A long delay stops the retry

- **WHEN** the delay the server asks for is above the cap
- **THEN** the tool stops retrying at once and the failure names the delay, or
  the cap when the value is above it

### Requirement: The embedding batch adapts to a size rejection

The embedding batch SHALL start at no more than 32. When the backend rejects a
batch as too large, the batch SHALL shrink, down to one, and the smaller size
SHALL be used for the rest of the run. A batch of one that is too large SHALL
be a permanent failure.

#### Scenario: A large batch is halved

- **WHEN** a batch of 32 is rejected as too large and a batch of 16 succeeds
- **THEN** the rest of the run uses batches of 16

#### Scenario: One passage is too large

- **WHEN** a batch of one is rejected as too large
- **THEN** embedding ends as a failure and the run continues with keyword
  search

### Requirement: A chat request is retried only before its first token

A chat request that fails with a transient error before any text has arrived
SHALL be retried within the same budget. After text has arrived, the failure
SHALL be reported and SHALL NOT be retried.

#### Scenario: A failure before the first token

- **WHEN** the chat request fails before any text has arrived
- **THEN** it is retried and the answer streams once the retry succeeds

#### Scenario: A failure after text

- **WHEN** the stream fails after text has arrived
- **THEN** the text so far is kept and the failure is reported, with no retry

### Requirement: A final failure names its attempts

A final failure SHALL name the last cause and SHALL NOT contain the API key.
When more than one attempt was made it SHALL name the attempts. An embedding
failure SHALL also name the backend address. A success after retries SHALL NOT
be reported as a failure.

#### Scenario: The attempts are named

- **WHEN** the retries end in failure
- **THEN** the message names the attempts and the last cause, and does not
  hold the key

#### Scenario: An embedding failure names the address

- **WHEN** embedding ends after a retry
- **THEN** the message also names the backend address

#### Scenario: A single attempt is not counted

- **WHEN** a permanent failure ends the request on its first attempt
- **THEN** the message does not name an attempt count

#### Scenario: A retried success is silent

- **WHEN** a request succeeds after a retry
- **THEN** the run reports its result as a success, with no failure for the
  retries
