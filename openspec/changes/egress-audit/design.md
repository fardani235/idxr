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
