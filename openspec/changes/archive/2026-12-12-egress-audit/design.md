# Design

## Context

See `proposal.md` for the motivation. The session applies the egress rule in
`session.Apply`: a configuration that sends data off the machine is refused
unless the confirmation is recorded beside the index, and the remote chat and
embedding clients are built there. The ask service (`internal/ask`) makes the
chat request and the optional re-ranking request; the indexer
(`internal/index`) makes the embedding requests in batches. The state
directory already holds the conversation store, and `session.StateDir` returns
it.

The clients differ in what they expose. `llm.Chat` has `Model`, `Origin`,
`Budget`, and `Stream`; it has no address. `Origin` is `local` for the local
client and the host for the remote one. The embedding interface exposes
`Address`. `llm.NewLocal` refuses any host that is not loopback, so the local
client is on this machine by construction; the only endpoint that leaves is
`remote.url`. `session.WorkspaceAt` maps the resolved folder to a workspace
name and returns `""` when the folder is not a workspace.

The request points know what a line needs: the ask service knows the question,
the sources, and the prompt cost; the rerank call knows the candidates and the
question; the indexer knows the batch and its text count.

## Goals / Non-Goals

**Goals:**

- One line per logical request that the tool sends to a remote endpoint that is
  not on this machine,
  with no text.
- The question hash, the counts, the endpoint, the model, and the workspace.
- A small, private file with a cap and one previous file.
- The last entries in `idxr doctor`.

**Non-Goals:**

- A new command, a remote log, or log signing and verification.
- Recording a request that did not leave the machine.
- Storing the question or any passage, even encrypted.
- A per-request disable switch.

## Decisions

### A small recorder

`internal/egress` holds the entry, the writer, the rotation, and the reader. An
entry is:

```go
type Entry struct {
    Time      time.Time
    Workspace string
    Endpoint  string
    Model     string
    Kind      string // "chat", "rerank", "embed"
    Passages  int    // sources, candidates, or texts
    Tokens    int    // estimated prompt or text tokens
    Question  string // SHA-256 hex of the cleaned question, empty for embed
}
```

The recorder's method is `Record(kind, model string, passages, tokens int,
question string)`; the log adds the time, the endpoint, and the workspace.

The session builds one `*egress.Log` with the state directory and the
workspace. It offers two views over the same file: `ChatRecorder()`, which is
nil unless the chat backend is the remote endpoint, and an indexer recorder
that is set only when embeddings are remote. The terminal chat and `ask` build
the service with `ChatRecorder()` (`internal/tui/chat.go`, `cmd/idxr/ask.go`);
the session's indexer uses the embedding view. The local chat, which is
loopback by construction, gets no view, so a local chat with remote embeddings
writes only the embedding lines. The log is nil when the state directory is
unknown, and every record is then a no-op.

### The endpoint and the locality

The ask service does not decide locality; the session does, because it builds
the clients and knows the backend. The views carry the endpoint and the
workspace; the call site supplies the model, because the chat and the
embedding model differ. The indexer's view is set only when embeddings are
remote.
A remote URL whose host is loopback is still a remote configuration for the
egress confirmation, which is URL-based; the log skips a loopback host,
because nothing leaves. That divergence is recorded in the README: a
confirmation can exist without a matching line.

### A request is a logical call

The ask service records a chat request after the prompt is fitted and after
the check that at least one source fits, immediately before `Stream`, so a
question that ends `NoRoom` writes nothing. It records a rerank request before
the call, with the candidate count and the token estimate from
`llm.RerankTokens`, a small exported helper that returns the same count
`RerankFits` computes. The indexer records each embedding batch before it is
sent. A retried protocol attempt inside `Stream` is not a second line. A batch
the endpoint rejects as too large and that is sent again in pieces is one line
per attempted batch.

### The workspace

The line records the workspace the resolved folder belongs to, found with
`session.WorkspaceAt(cfg, root, "")`, and `""` when the folder is not a
workspace (the mail folder, a web folder, a run with `--folder`). The doctor
shows the workspace of each entry, because one log is shared by every
workspace.

### A private, bounded file

The file is `egress.log` in the state directory, created 0600 and chmod 0600 on
every open for writing, one JSON object per line, written with `O_APPEND`. A small lock
(`egress.lock` in the same directory) serializes the size check, the rotation,
and the append, so two processes cannot rotate at once. At 1 MiB the file is
renamed to `egress.log.1`, the previous `.1` is replaced, and the new file
starts. A write failure is ignored: the answer and the index run continue. The
state directory is created 0700 when it is missing.

### The read

`idxr doctor` reads the last five entries, from the current file and from the
previous one when the current holds fewer, oldest first. It parses each line
and skips a line that cannot be read, counting it in the detail. A log that
exists but cannot be opened is a `warn` with the reason. The read takes no
lock, opens read-only, changes no mode, and creates no state directory; it
tolerates a rotation: a partial line is counted like a damaged one.
The check is `ok` when there is no log, when it is empty, or when the entries
are readable; it does not fail, because the log is a record, not a
requirement. The detail shows the time, workspace, endpoint, model, kind, and
counts; not the question hash and no text.

### Wiring

`ask.Options` gains a recorder; `ask.New` keeps it on the service; `Answer`
passes the cleaned question and the cost. `index.Indexer` gains a recorder
field; the session's indexer sets the embedding view, and the batch passes the
texts and the estimate. The terminal chat (`internal/tui/chat.go`) and `ask`
(`cmd/idxr/ask.go`) build the service with `ChatRecorder()`. The doctor check
reads the state directory from its options.

### Decisions made during implementation

These were open in the design and were decided while applying the change.

- **The question embedding is recorded.** A question asked with remote
  embeddings sends its retrieval query (the question and up to two before
  it) to the endpoint. Leaving it out would leave a request that carries the
  user's text invisible, which is what the log exists to prevent. The session
  wraps the search engine's embedder in a recorder; each query is an `embed`
  line of one text, with no question hash, as the spec gives an embedding
  line. The indexer keeps its own recorder field, as designed.
- **Locality is `Remote.OnThisMachine`.** The host of `remote.url` is checked
  with `llm.IsLoopbackHost` (`localhost` or a loopback address). A name that
  is not literally one of those, such as `localhost.` or a host that
  resolves to loopback, is recorded: an extra line is safer than a missing
  one.
- **The recorder hashes.** `Record` takes the cleaned question and hashes it
  inside `internal/egress`, so no call site can write the text by mistake.
  The JSON key is `question_sha256`, so the value is not read as the question.
- **The current file never passes the cap.** A line that would take the file
  past 1 MiB rotates it first. A rotation that fails (for example, a
  directory at `egress.log.1`) drops the line: the bound holds before the
  record.
- **Opening is hardened.** Every open of `egress.log` and `egress.lock` uses
  `O_NOFOLLOW` and `O_NONBLOCK` on Unix and checks for a regular file, so a
  symbolic link is never written through and a named pipe never blocks a
  request or the doctor. The lock is waited for at most 250 ms; after that
  the line is dropped. Where there is no advisory lock (Windows), the
  writes of one process are serialized by a mutex only.
- **Configuration values are bounded.** The workspace, endpoint, and model are
  cut to 256 bytes, so a line stays under the 8 KiB the reader accepts.
- **The reader reads the tail.** It looks at the last 64 KiB of each file, so
  a file that grew past the cap by some other means cannot make the doctor
  slow or large. Damaged lines are counted among the lines read back from the
  newest until five entries are found. A window that holds no newline, or
  whose cut part is longer than any line a writer produces, is one unreadable
  line, so a log that is not empty is never reported as empty.
- **A `--folder` run on a workspace's folder records that workspace.**
  `WorkspaceAt` maps the folder, not the flag; the index is the same one, so
  the name is accurate. A `--folder` run on another folder records `""`.
- **The doctor's detail.** One line: the count, the file, then per entry the
  UTC time, the workspace (or "no workspace"), the kind, the endpoint, the
  model, the count named for the kind (sources, candidates, texts), and the
  tokens grouped by thousands. Values from the file are cleaned and cut to 80
  characters.

### Decisions from the security review

An independent review of the implementation found no high-severity issue.
These were changed after it:

- **The doctor says "recorded", not "left".** An absent or empty log is
  reported as "no request has been recorded": a log that was deleted, or that
  could not be written, is absent too, so the report does not claim that
  nothing left the machine.
- **Locality is what the client enforces.** `Remote.OnThisMachine` is true
  exactly when the client is held to loopback addresses at connect time,
  which is now the case for an `https` endpoint whose host names this machine
  as well as for plain `http`. A `localhost` that resolves elsewhere is
  refused, not sent to unrecorded.
- **A log with a second hard link is refused for writing**, like a symbolic
  link. The reader does not check the link count: it only reads.
- **The lock is waited for at most 250 ms**, so a stuck holder cannot add
  more than that to a request.
- **The lock uses the targets the index lock uses** (Linux, macOS, and the
  BSDs); elsewhere the writes of one process are serialized by a mutex only.
- **The question hash stays a plain SHA-256**, as decided above: it lets a
  person check a remembered question with `sha256sum`. A salted hash
  (HMAC with a key in the state directory) would resist a guess from a copy
  of the log alone, and was not adopted; the README states the limit.

## Risks / Trade-offs

- **A hash of a short question is guessable.** → The item accepts a hash; a
  question that is a single common word has a weak hash. The log is 0600 and
  local; the alternative, no record, is worse.
- **The line is an attempt, not a delivery.** → A failed connection is logged;
  the README says "request".
- **The egress confirmation and the log use different rules.** → The
  confirmation is URL-based, the log skips loopback hosts. The README says so.
- **A hash of the cleaned question differs from what was typed.** → It is what
  was sent; the README says so.
- **The state directory may be absent.** → No log; the answer runs. The doctor
  says the log is absent.
- **Rotation races.** → One lock file serializes the three steps; a process
  that cannot take it skips the line rather than fail the request.
- **A read and a rotation overlap.** → The read is unlocked; a partial line is
  counted, not shown.
- **An `https://localhost` endpoint is held to loopback at connect time.** → A
  name that resolves elsewhere is refused, and the log skips it, because
  nothing leaves.
