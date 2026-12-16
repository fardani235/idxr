# Proposal

## Why

The index is brought up to date only when a person runs a command or starts the
terminal chat. As long as a workspace is being edited, `idxr ask` or the chat
has to rebuild the index first, and a long embedding pass can delay the next
question. A person who wants the index to follow edits while they work has no
process that watches the folder.

## What Changes

- Add `idxr watch [flags] [folder]`: it watches the selected workspace folder,
  runs the existing incremental index when files change, and keeps running
  until it is stopped.
- Run one incremental index when watch starts, then watch the folder tree for
  `.md`, `.markdown`, and `.pdf` changes. Bursts of changes are debounced into
  one run, and changes that arrive during a run cause one more run after it
  finishes.
- Use the existing indexer, session, egress rules, and write lock for every
  run where the platform provides it. An idle watch process holds no write
  lock, so a terminal index or another command can still run; a triggered run
  waits for any other writer.
- Use native file-change events on Linux, macOS and the BSDs, and Windows,
  without a new dependency. Skip hidden entries and symbolic links as the
  walker does. Run a periodic full incremental scan as the fallback for missed
  events and for a platform or directory where no native watcher can start.
- Report text progress, summaries, warnings, and problems on standard error.
  With `--json`, write one newline-delimited JSON event per line on standard
  output for the ready state, each run result and failure, and the stopped
  state.
- Stop cleanly on `SIGINT` and `SIGTERM`: cancel an active run, report the
  cancelled run, leave the previous index usable, and exit 130 or 143. Refuse
  an unconfirmed remote configuration before watching, as `idxr index` does.
- Update the command help, README, and `headless-commands` rules for the new
  non-interactive entry point.

## Capabilities

### New Capabilities

- `watch-mode`: the `idxr watch` command, folder selection, initial and
  debounced incremental runs, coalescing, native watcher and fallback scans,
  reporting, and clean interruption.

### Modified Capabilities

- `headless-commands`: `watch` joins the non-interactive entry points, and its
  newline-delimited JSON events are allowed on standard output while text
  reporting stays on standard error.

## Impact

- `cmd/idxr`: command dispatch, `watch` help, flags, reporting, and tests; it
  reuses the shared session and indexer rather than adding a second index path.
- A new watcher package with per-system implementations (inotify, kqueue, and
  `ReadDirectoryChangesW`) and a no-watcher fallback for other targets. It uses
  `golang.org/x/sys` already in the module; no new dependency is added.
- `internal/session` and `internal/index`: no schema or index behavior change;
  each watch run uses the existing write lock and incremental index. The
  README documents that a watcher may run alongside another writer.
- Tests for debounce, coalescing, hidden and symlink entries, directory
  create/remove/rename, periodic fallback, JSON stream events, lock contention,
  and signal interruption without requiring a specific filesystem.
