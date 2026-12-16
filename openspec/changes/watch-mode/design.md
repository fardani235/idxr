# Design

## Context

See `proposal.md` for the motivation and `specs/watch-mode/spec.md` for the
required behavior.

The repository already has the pieces the command needs:

- `cmd/idxr` dispatches the non-interactive commands. `runIndex` opens the
  shared session, calls `Session.Indexer`, reports the summary, and writes the
  index JSON document.
- `internal/session.Open` loads and resolves the configuration, applies the
  workspace and folder rules, checks the data-egress confirmation, opens the
  index, and builds the model clients. The terminal and command paths share
  this safety layer.
- `internal/index.Indexer.Run` performs the incremental walk, removes missing
  files, embeds when needed, and holds `write.lock` for the whole run where the
  platform provides advisory locks. A second writer waits for that lock until
  its context ends. The lock file is a no-op on targets without an advisory
  lock, including Windows. Readers do not take the write lock.
- `internal/index` has platform files for locks and open flags, and
  `golang.org/x/sys` is already a direct module dependency. There is no file
  watcher package and `go.mod` needs no new dependency.

The indexer skips hidden entries and does not follow symbolic links. A watch
process must observe the same folder the indexer walks and must not hold a
write lock while it is idle.

## Goals / Non-Goals

**Goals:**

- Keep the index of one selected workspace or folder current while it is edited.
- Run only one index run at a time per watcher, coalesce bursts, and queue at
  most one follow-up run for changes that arrive during a run.
- Use native change notifications where available, with a periodic scan that
  also recovers from missed events and dropped watches.
- Reuse the existing session, indexer, egress checks, and write lock.
- Report text diagnostics on standard error and a line-delimited JSON stream on
  standard output, and stop cleanly on a signal.

**Non-Goals:**

- No daemon mode, service unit, launch agent, or background install command.
- No new configuration key for debounce, periodic scanning, or watch state.
- No automatic source sync: watch indexes files already in the folder. It does
  not run `mail sync`, `web sync`, `google sync`, or `db sync`.
- No new index schema, index lock protocol, or model behavior.
- No watching several workspaces in one process.
- No following symbolic links or watching hidden directories.

## Decisions

### D1. The command and its lifecycle

`idxr watch [flags] [folder]` takes the same `--workspace`, `--folder`, `--json`,
and `--quiet` choices and the same one positional folder as `idxr index`. The
folder-selection validation is shared with `runIndex` so the two commands give
the same usage errors and status codes.

At startup, watch opens the shared session through the existing open path. That
applies the configuration, workspace, folder, and egress checks before any
watcher is created. It keeps that session open for the lifetime of the watch
process, as the terminal chat does, and closes it on exit. The settings are
read once; restarting watch applies a changed configuration. Before each run,
watch compares the session's open root with the directory now at the watched
path; if the folder was removed and replaced, it closes the session and opens
another one for the same path with the settings captured at start. If the
folder is missing or is not a directory, the run fails and watch keeps waiting.
Each run uses the session's existing indexer, so it sees the same index handle,
embedding client, egress log, and `e.ctx` cancellation as `idxr index`.

A failure of the initial checks exits before watching and writes no state. A
failure of a later run is reported as a failed run; watch continues waiting,
because a transient store, model, or lock error does not require restarting the
watcher.

Alternatives considered: opening a fresh session for every run would pick up
configuration changes without a restart, but it would also reapply setup and
index-upgrade work for every edit and would make the watch process's folder
change if the configuration changed. Keeping one session matches the terminal
chat and the existing lock lifecycle.

### D2. Run scheduling and coalescing

The watch loop has one active run and at most one pending trigger. An event
marks the folder dirty and resets a 500-millisecond debounce timer. When the
timer fires and no run is active, watch starts a run. If events arrive while a
run is active, they set a dirty flag; when the run finishes, watch starts one
more run after the remaining debounce period. A run never starts concurrently
with another run in the same process.

A periodic timer triggers a run every 5 minutes even when no event arrived. If
it fires during an active run, it sets the same dirty flag, so the follow-up
run covers both the period and any queued changes. The debounce and periodic
intervals are constants in the watch package with test hooks; they are not
configuration keys.

The initial run starts immediately after the watcher is established and the
`ready` event is written. Establishing the watch before the initial run means
changes made while a large first index runs still queue one more run. If watch
is stopped during the initial run, the normal cancellation path applies.

### D3. Native watcher with a periodic-scan fallback

A new internal package, `internal/watch`, provides a platform-neutral watcher
over one resolved root. Its controller maintains the set of visible
directories, adds and removes watches as directories appear and disappear, and
reports one signal for any change that could affect the walk. The controller
does not try to compute the exact file diff; the existing incremental indexer
does that, which keeps the platform code small and keeps the behavior equal to
`idxr index`.

The platform layer uses native kernel notifications:

- Linux uses inotify through `golang.org/x/sys/unix`, with one watch per visible
  directory and handling for `IN_Q_OVERFLOW`.
- macOS and the BSDs use kqueue through `golang.org/x/sys/unix`, with directory
  vnode events and a rescan when the event loses the path.
- Windows uses `ReadDirectoryChangesW` on each watched directory, with the same
  visible-directory set and error reporting as the other platforms.
- Build targets without a native implementation expose no watcher; the command
  reports the warning and uses the periodic scan only.

The controller walks the root and its visible subdirectories when it starts and
after a directory creation, removal, or rename event, adding new directories
and dropping stale ones. Every path check and directory listing goes through
an `os.Root` of the watched folder and checks each path component with Lstat,
so a directory swapped for a symbolic link cannot make the watcher look outside
the root. Visible means the same rule as the indexer: a name that does not
start with a dot and is not a symbolic link. Events for hidden paths are
ignored. The controller also keeps the set of visible supported files last
known in the folder, so a link put in place of an indexed file schedules a run
even on backends that watch only directories; a new link at a name that was
never a supported file does not. A directory that cannot be added to the watch
set causes one warning until it can be watched again; the periodic scan still
covers it. A watch setup failure at startup, such as inotify watch exhaustion,
is reported as a warning and leaves the process running with periodic scans
only.

The periodic timer lives beside the event timer in the run loop, and there is
no separate polling interval: the 5-minute periodic scan is the fallback. After
each periodic scan, the watcher re-walks the directory tree to recover watches
lost while events were missed. This also covers a platform event queue
overflow.

Alternatives considered: adding `fsnotify` would hide platform code but adds a
new dependency and still leaves recursion, hidden-entry, overflow, and
directory-rename behavior to this package. Polling alone would miss no events
but makes idle watch expensive and cannot meet the responsiveness of a change
trigger. Native watches plus periodic reconciliation fit the existing per-OS
file pattern.

### D4. Reusing the indexer and its write lock

A watch-triggered run calls the existing `Indexer.Run` with the watch context.
`Run` acquires `write.lock` for the run, waits for another writer, performs the
incremental update, and releases the lock before returning. Watch holds no
write lock while it waits for a change, so a terminal `idxr index`, an `ask`
that indexes, a chat update, or another watcher can run while watch is idle.

When two writers overlap, the lock wait uses the run context. A signal cancels
the wait and the run does not write. The lock is rechecked as the existing lock
code already does, so a cache entry removed by `idxr cache remove` cannot leave
a writer holding a lock on a deleted file. On targets where `lockFile` is a
no-op, including Windows, watch inherits the same limitation as the other
commands: SQLite's busy timeout applies to concurrent writes, and a second run
is not held in a cross-process wait. The existing egress confirmation, egress
log, embedding estimate, and per-run warnings come from the same session and
indexer; watch adds no second path to a model or to the database.

If `idxr cache remove` removes the watched workspace's index while watch is
idle, watch's open session behaves like an idle terminal chat: the cache entry
can be removed because no write lock is held, and the next run uses the open
session until an error or restart. This is the existing chat caveat; the README
will tell the person to stop watch before removing its index. A later change can
reopen the session per run if this becomes a problem.

### D5. Reporting and event shapes

Text mode uses the existing `e.say` path for the startup line, run summaries,
warnings, problems, run failures, and stop message, all on standard error.
Standard output stays empty. The startup line and progress lines are suppressed
by `--quiet`, while summaries, warnings, and problems remain, matching `idxr
index`.

JSON mode writes newline-delimited objects with `version` 1, `command` `"watch"`,
and an `event` field. The event names are:

- `ready`: after setup and before the initial run, with `folder`.
- `run`: after each run, carrying the fields of the `idxr index --json`
  document with `command` changed to `"watch"` and `event` set to `"run"`; a
  failed run has a non-empty `error` field, and a run cancelled by a signal has
  `cancelled` true and a non-empty `error`.
- `error`: a failure before watching starts or a usage error, with `error` and
  `folder`, followed by exit 1 or 2.
- `stopped`: after a signal stops watching, with `folder`, followed by exit 130
  or 143.

A shared helper builds the index result document for both `index` and watch so
the run event cannot drift from the index document. Progress, warnings, and
problem detail lines still follow the existing standard-error convention in
JSON mode; only the event lines go to standard output.

### D6. Stopping

The command uses the existing `cmdEnv` context, which the signal handler
cancels on the first `SIGINT` or `SIGTERM`. The run loop stops its timers, stops
starting queued runs, cancels the active indexer through the same context, and
waits for the active run to return and release its lock before closing the
session and exiting with `e.interrupted()` (130 or 143). A cancelled active run
writes its cancellation to standard error and, in JSON mode, emits its `run`
event with `cancelled` true and a non-empty `error` before the `stopped` event.
The existing signal handler's second-signal path still exits immediately with
`os.Exit`.

The watch loop checks the context before starting a run and after every
channel receive, so a queued run cannot start after a signal. Closing the
watcher and the session happens on every exit path, including startup
refusals.

## Risks / Trade-offs

- **Native watcher differences can miss or duplicate events** → the periodic
  full incremental scan covers missed events, and duplicate signals only cause
  an incremental run that sees unchanged files. The controller keeps platform
  code behind one interface and tests the event logic with a fake source.
- **A huge directory tree can exhaust watch limits** → add failures are
  warnings and the periodic scan continues; no watch failure aborts a running
  watcher. The interval is fixed rather than adaptive in the first version.
- **A long initial or changed-file run keeps watch busy** → only one run is
  active, changes set one queued trigger, and a signal cancels the active run
  without writing a corrupt index.
- **A stale session after `cache remove` or a config edit** → this matches the
  idle terminal chat caveat and is documented; restarting watch adopts the new
  configuration or index.
- **No new dependency means more platform code** → the shared controller holds
  the recursive, hidden, and coalescing rules; per-system files only implement
  add/remove/watch notifications, and cross-builds catch interface mistakes.
- **Periodic scans cost time on very large trees** → the existing incremental
  indexer skips unchanged file contents by size and modification time; the
  fallback is deliberately low-frequency and configurable in code only.

## Migration Plan

None. The feature is additive: an installation without `idxr watch` behaves as
before, the configuration file and index schema do not change, and no data is
migrated. A rollback removes the command and its platform watcher files; the
index remains usable by the existing commands.

## Implementation Notes

Decisions taken while applying the change, where the design left a choice
open:

- **N1. The periodic timer restarts after every run.** Every run is a full
  incremental scan, so "5 minutes" is measured from the last run, not from
  process start. A period that elapses during a run is owed: one follow-up
  run starts after the debounce and counts as the periodic one, and the
  watch set is walked again after it.
- **N2. The follow-up run waits a full debounce.** After a run that saw
  changes arrive, the next run starts 500 ms after the last of them, not
  after "the remaining debounce period"; the watcher folds signals into one,
  so a remaining period has no clock to be measured from.
- **N3. Runs are synchronous with the loop.** `watch.Loop.Serve` calls the
  run on its own goroutine, so runs cannot overlap by construction, and
  watcher warnings are written between runs, never interleaved with a run's
  lines.
- **N4. The rebuild reason is cleared after each run.** `Session.Indexer`
  passes `Session.Rebuilt` on every call; the watch clears it after each run
  so later runs do not repeat "The index was rebuilt". The index's own
  `MetaRebuildReason` keeps the reason until a run completes, so a failed or
  cancelled first run still reports it next time.
- **N5. Removal events are filtered by name.** The type of a removed entry is
  unknown, so a removal is a change when the path was a watched (or
  unwatchable) directory, the backend flags a directory, or the name has a
  supported extension. A removed symbolic link named `x.md` therefore causes
  one harmless incremental run.
- **N6. kqueue watches supported files too.** Directory vnode events do not
  report writes to a file in place, so on macOS and the BSDs each visible
  `.md`/`.markdown`/`.pdf` file holds a descriptor with `NOTE_WRITE`,
  `NOTE_EXTEND`, and `NOTE_ATTRIB`; a directory event re-lists that
  directory and compares visible entries, so a hidden or unsupported entry
  schedules nothing. Descriptors are opened with `O_NOFOLLOW|O_NONBLOCK`
  (and `O_EVTONLY` on macOS) and type-checked with `fstat`.
- **N7. Windows uses one non-recursive handle per visible directory**, opened
  with `FILE_FLAG_OPEN_REPARSE_POINT` and refused when it is a reparse point,
  so a junction or link is never watched, matching the other systems.
- **N8. Watch failures are aggregated.** Each walk reports newly unwatchable
  paths in one warning ("N paths cannot be watched, such as …"), and an
  overflow is reported once per periodic walk, so watch exhaustion on a huge
  tree cannot flood standard error.
- **N9. A signal during startup** (while the session opens, e.g. waiting for
  the write lock during an index upgrade) writes a `stopped` event with an
  empty folder and exits 130 or 143, because the status is a signal status.
- **N10. A broken event stream ends the watch.** When a `--json` event cannot
  be written, the active run is cancelled and watch exits 1: nobody reads
  the stream any more.
- **N11. Cross-build coverage.** `internal/watch` builds and vets for linux,
  darwin, freebsd, netbsd, openbsd, dragonfly, windows, plan9, solaris, and
  js/wasm. The `idxr` binary itself does not build for dragonfly or plan9
  because `modernc.org/sqlite` does not support them; that predates this
  change.
- **N12. Review fixes.** An independent review led to three changes. The
  Windows backend services every directory handle from one I/O completion
  port, with heap-allocated buffers and OVERLAPPED structures kept alive
  until each read's completion arrives, instead of one blocked thread per
  directory (which would hit the runtime's thread limit on a large tree, and
  kept the kernel's write target on a movable goroutine stack). A "gone" event
  for a path that is a real directory again re-watches it, which covers a
  late event after a walk re-added the directory and a kqueue descriptor
  number reused by a new watch. A directory is checked with `Lstat` before it
  is listed, so a directory swapped for a link is dropped, not followed.
