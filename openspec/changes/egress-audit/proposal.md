# Proposal

## Why

The egress confirmation records that sending notes to a remote endpoint is
allowed, not what was sent. A person cannot see which requests left the
machine, to which endpoint, when, or how much text they carried. The remote
chat and embedding requests are invisible after the confirmation, and a note
that holds something private leaves with no local record that it did.

The prompt already computes its passage and token counts, the indexer knows how
many texts it sends, and the state directory already holds the conversation
store. The missing piece is a small append-only record.

## What Changes

- Add an egress log: one JSON line per logical request that leaves the machine
  (a chat question, a rerank call, an embedding batch), with the time,
  workspace, endpoint, model, kind, passage or text count, estimated tokens,
  and a hash of the cleaned question. The question and the passages are never
  written.
- The session decides what can leave: it gives the ask service a recorder only
  when the chat backend is the remote one, and the indexer a recorder only when
  embeddings are remote. A local chat, which is loopback by construction, writes
  no chat line; local chat with remote embeddings writes only the embedding
  lines.
- The log lives in the state directory as `egress.log`, mode 0600, and rotates
  to one previous file when it reaches a size cap.
- A failed log write never fails a request; the answer or the index run
  continues.
- `idxr doctor` shows the last entries, including the workspace, so the record
  is visible without a new command.
- The egress confirmation and the remote-transfer rules stay as they are; the
  README gains a pointer to the log.

## Capabilities

### New Capabilities

- `egress-audit`: the log, its fields, its privacy, its cap, the best-effort
  write, and the read.

### Modified Capabilities

- `diagnostics`: the report includes the last egress entries and their
  workspace.

## Impact

- A small `internal/egress` package: the entry, the writer, the rotation, the
  reader.
- `internal/session`: builds the log with the workspace and the state
  directory; decides which client gets a recorder.
- `internal/ask`: records each remote chat and rerank request with its passage
  and token counts and the question hash; a question that ends with no room
  writes nothing.
- `internal/index`: records each remote embedding batch with its text count and
  estimated tokens.
- `internal/doctor`: a check that shows the last entries.
- The README's privacy and remote-transfer sections and the doctor table.
- No new dependency.
