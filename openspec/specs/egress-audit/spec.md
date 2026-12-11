# egress-audit Specification

## Purpose

Records what left the machine for a model endpoint, so a person can see the
requests without storing the text that was sent.

## Requirements

### Requirement: A request that leaves the machine is recorded

For each logical request the tool sends to a remote endpoint that is not on
this machine, the tool SHALL append one JSON object with the time, the workspace, the endpoint, the
model, the kind (`chat`, `rerank`, or `embed`), the passage or text count, the
estimated prompt or text tokens, and a hash of the cleaned question when the
request is a `chat` or a `rerank`. It SHALL NOT write the question, a passage,
a note, or any other text of the request.

#### Scenario: A chat request

- **WHEN** a question is sent to the remote chat endpoint
- **THEN** one line records the time, workspace, endpoint, model, the sources
  used, the prompt tokens, and the question hash

#### Scenario: A rerank request

- **WHEN** the re-ranking call is sent to the same endpoint
- **THEN** one line records the kind, the candidates, the estimated tokens, and
  the question hash

#### Scenario: An embedding batch

- **WHEN** the indexer sends a batch of texts to the remote embedding endpoint
- **THEN** one line records the kind, the text count, and the estimated tokens,
  and no question hash

#### Scenario: A question embedded for search

- **WHEN** a question is embedded with the remote embedding endpoint for
  meaning-based search
- **THEN** one `embed` line records one text and its estimated tokens, and no
  question hash

### Requirement: Only a remote request is recorded

A local chat, which is loopback by construction, SHALL write no line. A local
embedding SHALL write no line. A request to a remote endpoint whose host is
loopback SHALL not be recorded.

#### Scenario: A local chat with remote embeddings

- **WHEN** the chat backend is local and the embedding backend is remote
- **THEN** the embedding batches are recorded and no chat line is written

#### Scenario: A local chat and local embeddings

- **WHEN** both backends are on this machine
- **THEN** nothing is recorded

#### Scenario: A loopback remote endpoint

- **WHEN** `remote.url` is a loopback host
- **THEN** no line is written, and the egress confirmation is unchanged

### Requirement: A request is a logical call

A line SHALL record one chat question, one rerank call, or one embedding batch.
A retried protocol attempt SHALL NOT add a second line. A batch the endpoint
rejects as too large, and which is sent again in smaller pieces, SHALL be one
line per attempted batch.

#### Scenario: A retry

- **WHEN** the chat client retries a failed connection
- **THEN** the log still holds one line for the question

#### Scenario: A rejected batch

- **WHEN** an embedding batch is too large and is split
- **THEN** each attempted batch is one line

### Requirement: The log is private and bounded

The log SHALL be `egress.log` in the state directory, mode 0600, one JSON
object per line. The mode SHALL be set on every open for writing, not only when
the file is created. It SHALL rotate to one previous file when it reaches 1 MiB. A write
failure SHALL NOT fail the request that was logged.

#### Scenario: The file mode

- **WHEN** the log is opened for writing
- **THEN** it is readable and writable by the user only, even if it existed
  with a wider mode

#### Scenario: The cap

- **WHEN** the log reaches 1 MiB
- **THEN** it is renamed to `egress.log.1`, the previous `.1` is replaced, and
  a new file starts

#### Scenario: A write failure

- **WHEN** the log cannot be written
- **THEN** the answer or the index run continues, and no line is written

### Requirement: The log has no text

A line SHALL hold no question, passage, note, or answer text. The question
SHALL appear only as a SHA-256 hash of the cleaned question, without its
filters. The line SHALL hold the endpoint and the model name, which are
configuration, not note text.

#### Scenario: A question with a secret

- **WHEN** the question holds a password
- **THEN** the log holds its hash and not the password

#### Scenario: A filtered question

- **WHEN** the question carries a filter
- **THEN** the hash is of the question without the filter, which is what was
  sent
