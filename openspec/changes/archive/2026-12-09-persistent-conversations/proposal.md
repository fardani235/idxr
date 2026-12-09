# Proposal

## Why

A chat is lost when the terminal closes. A good answer can only be found
again by asking the same question, and an answer worth keeping has to be
exported before it scrolls away. The transcript lives in memory for one run.

## What Changes

- Conversations are stored in a SQLite file under the state directory, one
  record per workspace: the question, the answer, its cited sources, the
  model, and the time. The store is private to the user, bounded in size, and
  never holds a key or a password.
- The terminal chat saves each finished exchange automatically, except in a
  folder given for one run, which is not a workspace, and opens a history
  screen on `ctrl+l`: resume a conversation, start a new one, delete one after
  confirmation, export one, and open the bookmarks.
- `b` bookmarks the selected citation and `B` the answer. Bookmarks appear in
  the history screen and point back at the exchange they came from.
- `idxr sessions list|show|export|delete` manages the store without a
  terminal, with a JSON form.
- `ask --session <id>` continues a stored conversation and saves the new
  exchange. Without `--session`, `ask` writes nothing.
- A conversation exports as one Markdown file through the existing export
  writer, with the same escaping, mode, and file rules; a stored source is its
  reference line, because the passage is not kept.

## Capabilities

### New Capabilities

- `sessions`: the store, its bounds, the sessions command, continuing a
  conversation with `ask`, the terminal history screen, bookmarks, and the
  export of a conversation.

### Modified Capabilities

- `headless-commands`: the `ask` command gains `--session`, and its document
  names the session; `sessions` joins the non-interactive commands.
- `cited-chat`: the recall list is not written, while a stored conversation
  keeps its questions; a citation from a stored conversation copies its
  reference line only.
- `answer-export`: a citation from a stored conversation has no passage quote,
  because the passage is not stored.

## Impact

- A new `internal/conversation` package: the store, its schema, the bounds,
  and the Markdown export of a conversation.
- `cmd/idxr`: a `sessions` command, and `--session` in `ask`.
- `internal/tui`: saving a finished exchange, the history screen and its key,
  and the bookmark key.
- Tests for the store, the command, the resumed conversation, the screen, the
  bookmarks, and the export.
- The README section on sessions, and the `ask` help.
- No new module: SQLite is already a dependency through the index.
