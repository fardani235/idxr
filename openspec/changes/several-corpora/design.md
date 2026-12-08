# Design

## Context

See `proposal.md` for why. The current state that shapes the approach:

- `internal/config` holds one `folder`, a version with an in-memory migration
  chain (`migrations[i]` moves a raw document from version `i` to `i+1`), and a
  save that re-reads the file, lays the new document over it, and keeps the
  existing keys the new document does not name. `chunking` is deleted from the
  merged map when it is absent, which is the pattern for a removed key.
- `internal/index.Location(cacheBase, root)` names the index directory with
  `sha256` of the resolved folder path. The index records its root in
  `root_path`; `doctor` reads that value only to tell a created-but-empty index
  from a filled one.
- `internal/session.Open` resolves `cfg.Folder`, checks it, computes the
  location, applies the egress rule, and opens the index. It accepts an
  `Options.Folder` override that is not saved.
- The terminal interface, `index`, `ask`, `doctor`, `config`, and `mail` read
  `cfg.Folder`. The terminal opens setup when a folder argument differs.
- The egress confirmation is recorded next to the index, so it belongs to the
  folder, not to the configuration file.

## Goals / Non-Goals

**Goals:**

- A named list of corpora that a person can keep and switch between, from a
  terminal and without one.
- A name that identifies a corpus for selection, with the folder as the index
  key, so the cache does not change and the upgrade is a no-op on disk.
- The existing one-run folder override keeps working, including
  `IDXR_FOLDER`.

**Non-Goals:**

- Keeping an index when its folder moves; the index stays keyed by the folder.
- Per-workspace model, search, or mail settings.
- Deleting a folder or an index when a workspace is removed.
- A hosted service, accounts, or sharing between machines.
- Changing the mail folder rule beyond which folders it may not overlap.

## Decisions

### The configuration shape

```json
{
  "version": 2,
  "workspaces": [
    {"name": "default", "folder": "/home/you/notes"},
    {"name": "work", "folder": "/home/you/work-notes"}
  ],
  "active": "default",
  "chat": {"...": "..."}
}
```

The list is ordered, so the switcher and `list` have a stable order. `active`
names one workspace. The file no longer holds a top-level `folder`.

**The Go struct keeps two fields that the file does not hold:**

```go
Folder   string `json:"folder,omitempty"` // the folder this run uses
Selected string `json:"-"`                // the workspace this run names
```

- `Folder` is what the twenty existing readers (session, doctor, config, mail,
  TUI) already use. It is serialized so `idxr config` keeps its `config.folder`
  key, and it is deleted from the merged document before a write, so the file
  never holds it.
- `Selected` is the workspace a run named with `--workspace` or
  `IDXR_WORKSPACE`. It is not the file's `active`: a run must not change which
  workspace the next terminal start opens, and `config set` uses `Selected` to
  find the entry it writes. It is never serialized and never saved.

**The fill rule.** `Normalize` fills `Folder` **only when it is empty**, from
the active workspace, and never replaces a folder that is already set. That
keeps the order in `Apply` meaningful:

1. `Normalize` (fill an empty `Folder` from the active workspace);
2. the workspace selection (`Selected`, then `Folder` from that workspace);
3. the folder override (`Folder` from `IDXR_FOLDER`, `--folder`, or the
   terminal argument).

`Load` clears `Folder` after decoding when the list is not empty, so a stray
top-level `folder` in a hand-edited version 2 file cannot win over the active
workspace. `Save` calls `Normalize` too; a folder already set (the selected
workspace's) is left alone and is then deleted from the document.

**No in-memory fallback.** A `Config` with a folder and no list is not given a
synthetic `default` workspace. That fallback would erase the empty-list state
that `config` must report, and it would put a workspace in the effective
settings that the file does not hold. `config set` and the setup screen create
`default` explicitly, and the test builders (task 1.7) add a workspace.

A name is 1 to 64 characters of `[A-Za-z0-9._-]`, starting with a letter or
digit. Names compare ignoring case, and the stored spelling is what the screens
and documents show. Each folder is absolute, and two workspaces may not name
the same folder after `filepath.Clean`, so a trailing slash or `.` cannot
create a second name for one corpus. Symlinks are not resolved in the
configuration; that happens when the folder is used, as it does today.

`active` that names no workspace, or an empty list, is read as the first
workspace when there is one. A fresh file with no list is allowed and setup
adds the first one. `Save` writes an `active` that exists in the list when the
list is not empty.

### The migration

`migrate1to2` works on the raw document, as the chain does today:

- when a `folder` string is present and not empty, and there is no non-empty
  `workspaces` list, the list becomes
  `[{"name": "default", "folder": <value>}]` and `active` becomes `default`;
- when both a non-empty list and a folder are present, the list is kept and the
  folder is dropped;
- a `folder` that is null or empty means no workspace;
- a `folder` of any other type returns an error that names the shortened,
  escaped value, and `migrate` wraps it with the version; the file is refused;
- the top-level `folder` key is deleted from the map.

`Save` deletes the merged `folder` key **after** the merge, whether or not a
file existed (`merged := known` on a new path also needs the delete). The test
saves over a version 1 file and to a new path, and asserts that neither raw
document has `folder` and both have `version: 2`.

The name `default` is chosen rather than a name derived from the folder, so the
migration is deterministic and needs no per-system path rules. `idxr workspace
rename` changes it afterwards.

The two fixtures that use `"version": 2` as a *newer* file are
`internal/config/version_test.go:116` and `internal/config/fuzz_test.go:16`;
they move to 3. The assertions that the current version is 1 move to 2 in
`internal/config/version_test.go`, `cmd/idxr/config_test.go`,
`internal/tui/setup_test.go`, and the README examples. The fuzz round-trip also
gains `Workspaces` and `Active`.

### The index is unchanged

`internal/index` keeps `Location(cacheBase, root)` and the hash of the resolved
folder. A workspace is a name for a folder, not a second index identity, so:

- no adoption of an old index is needed;
- `rename` changes only the name in the configuration (`active` follows when it
  was the active workspace);
- `remove` deletes only the list entry;
- a folder move rebuilds, as it does today;
- the root recorded in a filled index always matches its key, so no new check
  is needed.

This is the main simplification against the earlier draft. Keeping the name as
the index identity would have required adoption under a write lock, a rename
that moves the cache directory, a root check before opening, and an API to
reset a current-schema index. None of that is worth one rare folder move.

### Validation

`config.Normalize` validates the structure only: names, unique names ignoring
case, unique cleaned absolute folders, and an active name that exists (or the
first). It does not resolve symlinks or stat folders, so a drive that is away
does not make `Load` fail, and `config`, `doctor`, `workspace list`,
`workspace remove`, and `config set` still run.

`session.CheckFolder` is the shared check for a folder chosen for indexing
(session setup, `workspace add`, `config set`, the setup screen); it resolves,
stats, and refuses. `doctor` checks the folder it reports with
`index.ResolveRoot` and `index.CheckOutside` directly, without writing.

`config` reports a missing folder for any workspace as a problem. `doctor`
reports a `fail` for the examined workspace's missing folder and `skip` for
another workspace whose folder is missing. Save does not require the folders of
unselected workspaces to exist.

### Selection

One precedence, implemented in `config.Apply` for the headless commands and in
`session.Open` for the TUI:

1. `IDXR_WORKSPACE`, then `--workspace`, selects a workspace: `Selected` is
   set, `Folder` becomes its folder, and `Active` is untouched.
2. `IDXR_FOLDER`, then `--folder`, then `session.Options.Folder` (the terminal
   folder argument) replaces `Folder` for the run. The folder is never saved by
   a run command.
3. Otherwise the active workspace's folder.

The folder deliberately wins over the workspace: it is an explicit one-run
choice, and with folder-keyed indexes it names the same index the workspace
would. `IDXR_WORKSPACE` with `--folder` is allowed and the folder wins.
`--workspace` with a folder is refused as a usage error (2) for `index`, `ask`,
and `doctor`, because both are explicit and one would silently win. Only
`index` takes a positional folder; `ask`'s positional is the question.

`config` and `config set` accept both: `config` shows the selected workspace
with the folder replaced for the run, and `config set` writes the folder into
the selected workspace. `config set` keeps applying the environment, so
`IDXR_WORKSPACE` chooses the entry and `IDXR_FOLDER` is the value it writes;
the file's `active` never changes.

An unknown workspace name returns a typed `config.UnknownWorkspaceError` (it
carries the name), so `openFailure` in `cmd/idxr/headless.go` can use
`errors.As` and print the `idxr workspace list` hint with status 1. An empty
list with no folder returns `session.ErrNoWorkspace`, mapped to the setup hint;
with a folder, the run uses the folder.

### The workspace command

```
idxr workspace list [--json]
idxr workspace add <name> <folder> [--json]
idxr workspace rename <old> <new> [--json]
idxr workspace remove <name> [--json]
idxr workspace use <name> [--json]
```

Each subcommand loads the configuration (no migration write), changes the
list, and saves once. `add` checks the folder with `CheckFolder`, so a folder
that holds idxr's own cache is refused before anything is written. `add` to an
empty list also sets `active`.

- `remove` deletes nothing on disk. Removing the active workspace makes the
  first remaining one active; removing the last leaves an empty list.
- `rename` checks the new name (folded) against the other workspaces **before
  anything else**, so a case-only rename is allowed and a collision is refused.
  It changes the name and, when the renamed workspace was active, `active`; the
  folder and index stay.
- `use` refuses a name that does not exist and a workspace whose folder is
  missing, naming the folder.

`list` prints text: each name and folder, with the active one marked. Every
subcommand with `--json` prints one document:

```json
{"version": 1, "command": "workspace", "ok": true,
 "workspaces": [{"name": "work", "folder": "/…"}], "active": "work",
 "error": ""}
```

`version` is the shared document version, not the configuration version. The
status is 0, 1 for a refused change, and 2 for a usage error, including no
subcommand. `workspace` joins the command names in the help text that must be
written as `./workspace` when it is a folder. `dispatch` gains `workspace`, and
`configFlags` gains `workspace` so the flag/env help test passes.

### The terminal screen

A new `scrWorkspaces` opens on `ctrl+g` from chat and from the setup screen.
`ctrl+g` is chosen because the text input already uses `ctrl+w` to delete a
word, and losing that in the question field is worse than a less obvious key.

- `enter` selects. The save runs as a command first; on success the answer in
  flight is stopped (`a.stop()`), the transcript, the filters, the pending
  question, and the current answer are cleared, the session is closed, and the
  new folder opens. On a save failure the old corpus stays open and the error
  is shown.
- `a` adds: a name field and the existing folder browser; saving checks the
  folder and writes.
- `r` renames the highlighted workspace; the name check is the command's.
- `d` removes it after a confirmation line; the active workspace may be
  removed, and the first remaining one becomes active.
- `esc` returns without saving.

The setup screen edits the active workspace's **folder** only and has no name
field; names are changed on this screen or with `idxr workspace rename`. Its
result updates the active workspace's entry, or creates `default` when the list
is empty, and calls `Normalize`, so the in-memory configuration matches the
file that `Save` writes; `setupSaved` keeps that normalized configuration.

The folder argument is a one-run override, as it is for `index`:
`openIndex` passes it as `Options.Folder` and the terminal opens that folder
without saving. On a first run, when there is no configuration at all, it
pre-fills setup instead, because there is nothing to open and the first
workspace must be created.

### Doctor and mail

`doctor` gains `Options.Workspace`, resolves the workspace's folder, and names
the workspace in the folder check beside the path. A missing examined folder is
`fail` with a hint that names both `IDXR_WORKSPACE` and `IDXR_FOLDER`; another
workspace whose folder is missing gets a `skip` check that names it; an empty
list is `fail` with the setup hint and status 1. It stays read-only.

The mail overlap check runs against **every** workspace's folder and the
effective folder of the run (which may be a one-run override), not just the
selected one: the mail sync writes generated notes, and a folder that overlaps
an unselected corpus is still a corpus the indexer may read. `CheckMailFolder`
takes the list, or is called once per folder; the first overlap is the error
and names both folders. The mail commands layer their settings like the other
commands, so an unknown `IDXR_WORKSPACE` fails them too; it selects no folder
for mail, because every workspace is checked.

### Egress and concurrency

The egress confirmation stays beside the index and does not change: the folder
is the identity.

Each `workspace` subcommand reads, changes, and writes the file once. Two
commands that start together can therefore lose one change (last writer wins);
this is stated as a limitation rather than adding a configuration lock, because
the commands are short and the tool is used by one person at a time.

## Risks / Trade-offs

- **The derived `Folder` can be stale if a caller sets it and changes the
  list.** → `Normalize` fills only an empty folder, and every selection sets it
  explicitly; a run never writes the file.
- **A folder move still rebuilds the index.** → Accepted; the name is a label,
  and the cache key does not change on upgrade.
- **`config` exits 1 while any workspace's drive is away.** → Documented; the
  run commands need only the selected workspace.
- **`IDXR_WORKSPACE` with `--folder`: the folder wins.** → One sentence in the
  README and the help text; the explicit flag pair is refused.
- **Two `workspace` commands at once: last writer wins.** → Stated; no lock.
- **A downgrade cannot read a version 2 file.** → The version requirement and
  the upgrade note state it; the index is untouched, so a downgrade only needs
  the old configuration file back.

## Migration Plan

1. The first run of the new build reads a version 1 file, migrates it in
   memory, and writes version 2 only when something saves (setup, `workspace`,
   `config set`). `Save` removes the old `folder` key on both the existing-file
   and new-file paths.
2. Nothing in the cache changes: the same folder is the same index file.
3. Rollback: restore the version 1 configuration file; the index still matches
   its folder key.

## Decisions made during implementation

These were open or unstated in the plan above; each was decided while
applying the change and is recorded here with the reason.

- **`Load` ignores a top-level `folder` in a version 2 file whatever the
  list holds**, not only when the list is not empty. With an empty list a
  stray `folder` would otherwise be a corpus the list does not show, and it
  would be dropped silently at the next write anyway.
- **The migration expands a leading `~`** in a version 1 folder. Version 1
  accepted `~/notes` and resolved it at run time; refusing it after the
  upgrade would make an existing file unreadable.
- **A workspace folder may hold control characters.** The file system allows
  them, an earlier file could hold such a folder, and the repository's rule
  is to clean at display time (`safetext`); every new display path does.
  A folder is still refused when it is empty, longer than 4096 bytes, or not
  absolute. Messages quote a folder escaped, shortened only past 512 bytes so
  a real path is named in full.
- **`config set` does not require the other workspaces' folders to exist**;
  `config` reports them as problems. A drive that is away does not block a
  change to another setting (the design's "Save does not require the folders
  of unselected workspaces").
- **Unknown keys inside a workspace entry are kept.** The list is written in
  its new order, and each entry is merged over the existing entry with the
  same name (ignoring case), or else the same folder, so a rename or a moved
  folder keeps the entry's other keys.
- **The list rules live in `internal/session/workspaces.go`** (`AddWorkspace`,
  `RemoveWorkspace`, `RenameWorkspace`, `UseWorkspace`) and both the command
  and the terminal screen call them, so the rules exist once.
- **Duplicate folders are also compared with symbolic links resolved**
  (`session.WorkspaceAt`), in `workspace add`, `config set`, and the setup
  screen, so a link to a workspace's folder is not a second name for one
  corpus and one index. `Normalize` compares cleaned paths only, because it
  does not touch the disk.
- **`workspace add` refuses a folder that overlaps the mail folder**, the
  same rule `config` applies: generated mail inside a corpus would be indexed.
- **The terminal reads the file again before each workspace change** and
  writes the change over it, so a change made meanwhile by `idxr workspace`
  or `config set` is kept. Last writer still wins for simultaneous writes.
- **Removing the open workspace in the terminal opens the new active one**;
  with none left, the open folder stays open for the run and the next start
  opens setup.
- **A configuration with an empty list is a first run in the terminal**: setup
  opens, pre-filled with a folder argument when there is one.
- **A switch clears the egress confirmation in memory**, so a confirmation
  given in setup for one folder can never be recorded for another.
- **A setup save drops a folder given for the run** and opens the folder the
  screen showed, clearing the transcript. The setup screen shows the active
  workspace's folder (or, on a first run, the field as edited), so the
  confirmation it records, and what is sent after it, must be for that
  folder and never for the run's folder. Found by the independent review.
- **When the workspace screen changes the active workspace under setup, the
  folder field shows the new active workspace's folder**, so a save does not
  write the old field into another workspace.
- **A one-run folder that is refused by the egress rule is not opened.** The
  setup screen shows the active workspace's folder, so a confirmation there
  would be given for a folder the person did not see. The message names the
  run's folder and says to add it as a workspace to confirm it.
- **`doctor` adds a `workspaces` check** (count, active, examined) and one
  `workspace` check with status `skip` per other workspace whose folder is
  missing. An unknown `--workspace`/`IDXR_WORKSPACE` fails the folder check
  with the `idxr workspace list` hint; the configuration check stays `ok`
  because the file itself is fine.
- **`Apply` still lays the selection and the folder over the settings when
  another value is invalid**, so `config` shows and checks the folder that
  was asked for and reports every problem at once.
- **`idxr workspace` takes `--json` before or after the arguments**, and
  `--` ends the flags so a folder starting with `-` can be given.
- **The key hints fit 80 columns.** The chat hint with an answer selected
  drops `ctrl+r` (the idle hint names it). The setup help falls back to a
  short form that abbreviates the workspace key to `ctrl+g` and keeps
  `ctrl+r check`, because the setup screen is where a service is checked
  again.
- **A switch during an answer does not wait for the answer's goroutine.**
  The answer is cancelled and its later events are ignored; the session is
  closed after it, and `database/sql` lets a query already running finish
  before the store closes. Nothing more is sent: the request was cancelled.
