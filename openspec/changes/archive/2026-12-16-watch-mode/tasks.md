# Tasks

## 1. The file watcher package

- [x] 1.1 Add `internal/watch` with a platform-neutral controller over one resolved root: maintain the visible directory watch set and known supported files through an `os.Root` of the folder, skip names starting with a dot and symbolic links, add watches for created directories, drop removed or renamed directories, report a generic changed signal, report overflow and watch errors, and reconcile the tree after a scan. Test the controller with a fake platform watcher for create, modify, rename, and remove events; hidden entries, links, a link replacing a known file, path checks staying inside the root; directory creation and removal; overflow; a directory that cannot be watched warning once and keeping watch running; and reconciliation.
- [x] 1.2 Add the Linux inotify implementation using `golang.org/x/sys/unix`, with one watch per visible directory, event mapping to the controller, overflow handling, and cleanup on close. Verify with a Linux smoke test on a temporary tree and with the shared controller tests.
- [x] 1.3 Add the macOS and BSD kqueue implementation using `golang.org/x/sys/unix`, with directory vnode events, path recovery after a rename, overflow or revoke handling, and cleanup on close. Verify with the shared controller tests and cross-builds for darwin and a BSD.
- [x] 1.4 Add the Windows `ReadDirectoryChangesW` implementation and the fallback watcher for targets without native notifications that reports no native watcher so watch uses periodic scans only. Verify the shared controller tests, Windows and darwin cross-builds, a non-native target cross-build such as plan9, and that `go.mod` and `go.sum` gain no dependency.

## 2. The watch command

- [x] 2.1 Add `idxr watch` dispatch, help, and flags (`--workspace`, `--folder`, `--json`, `--quiet`, one positional folder), sharing folder-selection validation with `idxr index`. Open the shared session once for the run, close it on every exit, and refuse missing configuration, workspace, unusable folder, and unconfirmed remote configuration before creating a watcher. Verify the dispatch, help, successful workspace and folder selections leaving the configuration unchanged, usage status 2 refusals, status 1 setup and egress refusals, and that a refusal creates no watcher or writes no file.
- [x] 2.2 Extract the index run result and reporting shared by `idxr index` and watch so a watch `run` event carries the same fields as the index document. Verify the existing index command tests still pass and a watch run event has the index document's keys with `command` `watch` and `event` `run`.
- [x] 2.3 Add the run loop: initial run, 500 ms debounced run after changes, one queued run for changes during an active run, 5-minute periodic run, periodic reconciliation of the watch set, and no concurrent runs. Each run calls the existing session indexer and therefore its write lock; an idle watcher holds no index lock. Verify initial run, burst coalescing, change during a run, a replaced folder reopening the session for the new root, periodic fallback, watcher-unavailable fallback, a failed run that leaves watch running, and another writer's lock causing a wait.
- [x] 2.4 Add reporting: startup, summaries, warnings, problems, run failures, and stop messages on standard error in text mode with empty standard output; newline-delimited JSON events `ready`, `run`, `error`, and `stopped` on standard output with version 1 and command `watch`; `--quiet` suppresses the startup line and progress lines only. Verify text output, JSON event keys and ordering, error and usage events, diagnostics on standard error, and quiet mode.
- [x] 2.5 Add clean signal handling: stop timers, start no queued run, cancel an active run or lock wait, wait for the run to finish and release the lock, leave the previous index usable, report a cancelled run before `stopped`, and exit 130 or 143. Verify stopping while idle, during a run, and while waiting for the write lock, the cancelled run's text and `run` event with `cancelled` true and non-empty `error` before `stopped`, that a later question uses the previous index, and that a second signal exits at once.
- [x] 2.6 Update the README and command help: the `idxr watch` command and flags, initial and debounced runs, JSON events, periodic fallback, shared write lock, stopping, and the caveat that a watched workspace's cache entry should not be removed while watch is open. Update the command list, main usage, the limits bullet that says the folder is not watched while the tool runs, and README/help test assertions including the general output and workspace sections; verify the documented commands run as written and tests pass.

## 3. Integration checks

- [x] 3.1 Run `gofmt -l cmd internal`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, the Windows and macOS cross-builds, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/watch ./cmd/idxr ./internal/session ./internal/index`. Verify all pass.
- [x] 3.2 Run `openspec validate watch-mode --strict`, `openspec validate --all --strict`, and `openspec validate --archived --strict`. Verify all pass.

## Workflow follow-up

- Review the change before implementation.
- Apply the change, then archive it after review and verification.
