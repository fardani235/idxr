# watch-mode Specification

## Purpose

Keeps a workspace's index current while its folder is edited, so a question can
use new passages without a separate index run.

## Requirements

### Requirement: The watch command selects a folder

`idxr watch` SHALL select its folder as `idxr index` does: the active workspace
by default, a workspace named by `--workspace` or `IDXR_WORKSPACE`, and a folder
named for the run by `--folder`, `IDXR_FOLDER`, or the one positional argument.
It SHALL accept `--json` and `--quiet`, SHALL NOT change the configuration, and
SHALL write nothing inside the indexed folder.

#### Scenario: Active workspace

- **WHEN** watch runs with no workspace or folder choice
- **THEN** it watches the active workspace's folder

#### Scenario: Named workspace

- **WHEN** watch runs with `--workspace` or `IDXR_WORKSPACE`
- **THEN** it watches that workspace's folder and leaves the active workspace
  unchanged

#### Scenario: Folder for the run

- **WHEN** watch runs with `--folder`, `IDXR_FOLDER`, or one positional argument
- **THEN** it watches that folder for this run and saves nothing

#### Scenario: Usage refusals

- **WHEN** `--workspace` is given with a folder, or a second or empty folder
  argument is given
- **THEN** watch exits 2 and names the problem

### Requirement: Checks before watching

Before it watches or indexes, `idxr watch` SHALL apply the same configuration,
workspace, folder, and egress checks as `idxr index`. A missing configuration, a
missing or unknown workspace, an unusable folder, or an unconfirmed remote
configuration SHALL make it exit 1, name the next step, change nothing, and
start no watch.

#### Scenario: Missing setup

- **WHEN** there is no configuration or the configuration holds no workspace
- **THEN** watch exits 1 and names the setup step

#### Scenario: Unknown workspace

- **WHEN** `--workspace` or `IDXR_WORKSPACE` names a workspace that does not
  exist
- **THEN** watch exits 1 and names `idxr workspace list`

#### Scenario: Unusable folder

- **WHEN** the folder contains idxr's own cache, configuration, or state
  directory, or the selected path is missing or not a directory
- **THEN** watch exits 1 and names the folder

#### Scenario: Unconfirmed remote configuration

- **WHEN** the configuration sends data off the machine and has not been
  confirmed here
- **THEN** watch exits 1, names the setup screen, and indexes and sends nothing

### Requirement: One initial run and debounced runs

`idxr watch` SHALL run one incremental index when it starts. After that, it
SHALL schedule one run after a quiet period of 500 milliseconds from the last
file change. A change during an active run SHALL NOT start a second concurrent
run, and SHALL cause exactly one more run after the active run finishes.

#### Scenario: Initial run

- **WHEN** watch starts on an existing folder
- **THEN** one incremental index run completes before watch waits for changes

#### Scenario: Burst of changes

- **WHEN** several watched files change within 500 milliseconds
- **THEN** one index run starts after 500 milliseconds of quiet

#### Scenario: Change during a run

- **WHEN** a file changes while a watch-triggered run is active
- **THEN** no second run starts concurrently and one run follows the active run

#### Scenario: Incremental behavior

- **WHEN** a watch-triggered run sees unchanged files and a removed file
- **THEN** unchanged files are not read again and the removed file loses its
  passages

### Requirement: Watched entries and directories

The watcher SHALL cover visible `.md`, `.markdown`, `.pdf`, `.txt`, `.html`,
`.docx`, and `.epub` files in the resolved folder and its visible
subdirectories, and SHALL ignore hidden entries and symbolic links as the
indexer's walk does. It SHALL add watches for directories created later and
stop watching directories removed or renamed.

#### Scenario: File changes

- **WHEN** a visible supported file is created, changed, renamed, or removed
- **THEN** a watch-triggered run is scheduled

#### Scenario: Hidden entries and links

- **WHEN** only a hidden entry or a symbolic link changes
- **THEN** no watched-file change is scheduled and the link is not followed

#### Scenario: Directory created

- **WHEN** a visible directory and a file inside it are created
- **THEN** the directory is watched and a run is scheduled

#### Scenario: Directory removed or renamed

- **WHEN** a watched directory is removed or renamed
- **THEN** the old path is no longer watched and a run is scheduled

### Requirement: Periodic scan and watcher fallback

`idxr watch` SHALL run an additional incremental index every 5 minutes, so
changes missed by the platform watcher, a full event queue, or a dropped watch
are still picked up. When the platform watcher cannot be created or a directory
cannot be watched, watch SHALL report a warning on standard error and continue
with the periodic scan rather than exit.

#### Scenario: Periodic scan

- **WHEN** no file event has arrived for 5 minutes
- **THEN** one incremental index run starts and picks up any missed change

#### Scenario: Watch error

- **WHEN** the platform reports a full event queue or a directory cannot be
  watched
- **THEN** watch reports the warning and keeps running

#### Scenario: Watcher unavailable

- **WHEN** the platform has no native watcher or the platform watcher cannot be
  started
- **THEN** watch reports the warning, still runs the initial index, and
  continues with periodic scans

### Requirement: Runs share the existing index lock

Each watch-triggered run SHALL use the existing session, incremental indexer,
and write lock where the platform provides it. An idle watcher SHALL hold no
index lock, so another `idxr index`, `ask`, chat, or `watch` can run;
overlapping runs SHALL wait for the write lock where the platform has advisory
locks and then use the index as the other run left it.

#### Scenario: Idle watcher

- **WHEN** watch is waiting for changes
- **THEN** another `idxr index` command can run and finish without waiting for
  watch

#### Scenario: Another writer holds the lock

- **WHEN** a watch-triggered run starts while another process holds the write
  lock
- **THEN** the watch run waits and runs after that writer releases the lock

#### Scenario: Signal while waiting for the lock

- **WHEN** a signal arrives while a watch run waits for the write lock
- **THEN** the wait stops and the run does not write

### Requirement: Text reporting on standard error

Without `--json`, `idxr watch` SHALL write its startup line, each run's summary,
warnings, problems, run failures, and stop message to standard error, and SHALL
leave standard output empty. With `--json`, progress, warnings, and per-problem
lines SHALL still go to standard error while standard output carries only the
event lines. With `--quiet`, the startup line and progress lines SHALL be
omitted.

#### Scenario: Text run

- **WHEN** watch starts and a change triggers a run
- **THEN** the startup and run summary are on standard error and standard
  output is empty

#### Scenario: JSON diagnostics

- **WHEN** a run reports progress or a problem with `--json`
- **THEN** the diagnostic lines are on standard error and standard output holds
  only JSON events

#### Scenario: Quiet

- **WHEN** `--quiet` is given
- **THEN** the startup line and progress lines are not written, while
  summaries, warnings, and problems remain

### Requirement: The watch JSON stream

With `--json`, `idxr watch` SHALL write one JSON object per line on standard
output. Every event SHALL carry `version` 1 and `command` `watch`, with an
`event` name. A check failure before watching starts SHALL exit 1 and write one
`error` event with `error` set; a usage error SHALL exit 2 in the same form.

#### Scenario: Ready event

- **WHEN** watch passes its checks and starts
- **THEN** one ready event carries `event` `"ready"` and the folder before the
  initial run

#### Scenario: Run event

- **WHEN** a run completes or fails
- **THEN** one event carries `event` `"run"` and the fields of an index JSON
  document, with `error` non-empty on failure

#### Scenario: Failed run continues

- **WHEN** a run fails after watch has started
- **THEN** the failure is reported and watch keeps watching

#### Scenario: Stopped event

- **WHEN** watch is stopped by a signal
- **THEN** one event carries `event` `"stopped"` and the folder before exit

#### Scenario: Startup error event

- **WHEN** watch fails a check or has a usage error before starting with
  `--json`
- **THEN** one event carries `event` `"error"` and the message, and watch exits
  without watching

### Requirement: Clean stop on a signal

On `SIGINT` or `SIGTERM`, `idxr watch` SHALL stop scheduling runs, cancel an
active run, wait for it to release its lock, leave the previous index usable,
and exit with 128 plus the signal number. A cancelled run SHALL be reported as
cancelled on standard error and, with `--json`, as a `run` event with
`cancelled` true and a non-empty `error` before the `stopped` event. A second
signal SHALL end the process at once.

#### Scenario: Stop while idle

- **WHEN** `SIGINT` or `SIGTERM` arrives while watch waits for changes
- **THEN** it exits 130 or 143 without starting a new run

#### Scenario: Stop during a run

- **WHEN** `SIGINT` or `SIGTERM` arrives during a watch-triggered run
- **THEN** the run is cancelled, no queued run starts, and a question still uses
  the previous index

#### Scenario: Cancelled run report

- **WHEN** a signal cancels an active watch-triggered run
- **THEN** the cancellation is written to standard error and, with `--json`, a
  `run` event with `cancelled` true and a non-empty `error` comes before the
  `stopped` event

#### Scenario: Second signal

- **WHEN** a second signal arrives while a run is stopping
- **THEN** the process exits at once
