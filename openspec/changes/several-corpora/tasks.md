# Tasks

## 1. The configuration holds workspaces

- [x] 1.1 Add `Workspace` (`name`, `folder`), `Workspaces`, `Active`, a serialized `Folder`, and a non-serialized `Selected` to `Config`. `Normalize` checks the name rule, unique names ignoring case, unique absolute folders after `filepath.Clean`, the active fallback, and fills `Folder` only when it is empty. `Load` clears `Folder` when the list is not empty, so a stray key cannot win. Test every rule and that a selection or override set before `Normalize` survives.
- [x] 1.2 Bump `CurrentVersion` to 2 and add `migrate1to2`: move a non-empty string `folder` to one workspace named `default`, keep a non-empty list over the folder, treat null and empty as absent, and refuse another type with the escaped value in the message. Make `Save` delete the merged `folder` key after the merge, on both the existing-file and new-file paths. Test a version 0 file, a version 1 file with and without a folder, a file with both, a non-string folder, unknown keys, and a save over a file and to a new path that leaves no `folder`.
- [x] 1.3 Raise the two "newer version" fixtures to 3 (`internal/config/version_test.go`, `internal/config/fuzz_test.go`) and the current-version assertions to 2 in `internal/config/version_test.go`, `cmd/idxr/config_test.go`, `internal/tui/setup_test.go`, and the README. Add `Workspaces` and `Active` to the fuzz round-trip. `go test ./internal/config ./cmd/idxr ./internal/tui`.
- [x] 1.4 Add `IDXR_WORKSPACE` and `Overrides.Workspace` to the overlay, and `config.UnknownWorkspaceError` carrying the name. `Apply` normalizes, selects the workspace into `Selected` and `Folder` without touching `Active`, then applies the folder override. Add the `workspace` entry to `configFlags` and the help text. Test the variable, the flag, the order, and the flag/help counts. The README/overlay E2E check fails until task 6.1, which is expected.
- [x] 1.5 Update `idxr config set`: copy the effective folder into the selected workspace's entry (creating `default` when the list is empty) before saving, leave `active` unchanged, and keep the environment as a write input (`IDXR_WORKSPACE` selects, `IDXR_FOLDER` is written). Test the raw `workspaces[i].folder`, the unchanged `active`, a fresh file, the cache-directory refusal, and a folder another workspace names.
- [x] 1.6 Update `idxr config`: the text form lists the workspaces, marks the file's active one, and marks the selected one when it differs; the JSON document carries `version`, `command`, `ok`, `path`, `written`, `config`, `problems`, `warning`, and `error`; `config.folder` is the effective folder (selected or one-run); a missing folder for any workspace and an empty list are problems; `--workspace` and `--folder` are shown. Test the keys, the text, the two problems, and the one-run folder.
- [x] 1.7 Update the shared test builders and path helpers so a config gets a workspace for its folder: `session_test`, `tui/harness_test`, `doctor_test`, `cmd/idxr/headless_test`; add a `setFolder` helper in the packages that assign `Folder` directly. `go test ./...` compiles and passes.

## 2. A session selects a workspace

- [x] 2.1 Add `Options.Workspace`, apply it through the overlay into `Selected` and `Folder`, and add `session.ErrNoWorkspace` for an empty list with no folder. Test the precedence (workspace, then the folder override, then the active one), that `Active` is unchanged, an unknown name, and the empty-list error.
- [x] 2.2 Add `openFailure` cases with `errors.As`: an unknown workspace names `idxr workspace list`; no workspace names the setup screen. Test both messages and the status.
- [x] 2.3 Keep `IDXR_FOLDER`, the positional folder on `index`, and `--folder` as one-run values that are not saved; test that the file is unchanged after each.

## 3. The workspace command

- [x] 3.1 Dispatch `workspace`, add its help, and add it to the list of names that a folder must be written as `./workspace`. Implement `list` as text and `--json`; `list` writes no file. Test the order, the active marker, the dispatch collision, and that nothing is written.
- [x] 3.2 Implement `add <name> <folder>` with `CheckFolder`, and `use <name>`; adding to an empty list makes the workspace active; `use` refuses a name that does not exist and a workspace whose folder is missing. Test a valid add, a folder holding idxr's directories, a duplicate name, a duplicate folder, and both `use` refusals.
- [x] 3.3 Implement `remove <name>`: the active workspace removed selects the first remaining, the last leaves an empty list, and nothing on disk is deleted. Test each case, the folder unchanged, and reuse of the index after a remove and add.
- [x] 3.4 Implement `rename <old> <new>`: check the folded name against the other workspaces before anything else, allow a case-only rename, update `active` when the renamed workspace was active, and change nothing else. Test the rename, the case-only rename, the conflict, and that a save failure leaves the old name.
- [x] 3.5 Add the JSON document (`version`, `command`, `ok`, `workspaces`, `active`, `error`) and the statuses 0, 1, and 2, including no subcommand. Test a success, a refused change, a usage error, and the key list.

## 4. Every entry point selects a workspace

- [x] 4.1 Add `--workspace` to `index`, `ask`, `doctor`, and `config`; the flag beats `IDXR_WORKSPACE`; `index`, `ask`, and `doctor` refuse `--workspace` with `--folder` or (for `index`) a positional folder as a usage error (2); `config` shows both; an unknown name is 1 and names `idxr workspace list`; `IDXR_FOLDER` still wins for a run. Test each case.
- [x] 4.2 Add `doctor.Options.Workspace`, resolve the workspace's folder, name it in the folder check, use `errors.As` for the unknown name, and report a missing examined folder as `fail` and another missing folder as `skip`; an empty list is `fail` with the setup hint. The hint names both variables. Test the report and that it writes nothing.
- [x] 4.3 Handle the empty list end to end: `config` reports a problem with the setup hint, `doctor` fails, and `index` and `ask` without a folder refuse with the setup hint while `--folder` still works. Test each.
- [x] 4.4 Check the mail folder against every workspace's folder and the effective one-run folder, in `config` and in `mail setup`, `sync`, and `status`; update `session.CheckMailFolder` and its test; the first overlap is the error and names both folders. Test a folder inside a second workspace's corpus and one under `IDXR_FOLDER`.

## 5. The terminal switches workspaces

- [x] 5.1 Add `scrWorkspaces` and `ctrl+g` (the text input uses `ctrl+w`), the chat footer entry, and the setup entry. Test with the TUI harness, including a folder path with spaces typed before the key.
- [x] 5.2 Make `enter` save first as a command; on success stop an answer in flight, clear the transcript, the filters, the pending question, and the current answer, close the session, and open the new folder; on failure keep the old corpus and show the error. Test a switch between two folders, a switch during an answer, and a failed save.
- [x] 5.3 Add, rename, and remove on the screen, with a confirmation before removal and no name field on setup. Test each action and that the configuration changes only on confirmation.
- [x] 5.4 Make the setup result update the active workspace's entry, or create `default`, and call `Normalize`; keep the normalized configuration in `setupSaved`; pass the folder argument through `Options.Folder` in `openIndex`; remove the `folderChanged` setup trigger for an existing configuration; keep the first-run pre-fill. Test the saved entry, the in-memory list, and the one-run folder.
- [x] 5.5 Add the same key to the setup screen's help line and make `esc` return there without saving. Test both.

## 6. Documentation

- [x] 6.1 Update the README: the workspace list, `idxr workspace`, `--workspace` and `IDXR_WORKSPACE`, `ctrl+g`, the version 2 file and the upgrade note, the rollback, `config set` writing the environment, and the limits (shared active workspace, an away drive, last writer wins). Check the anchors and the make-target list.
- [x] 6.2 Update the help text and `idxr --help` so the new command, the flag, the two variables, and the `./workspace` rule sit beside the existing ones, and check that the text matches the README.

## 7. Verification

- [x] 7.1 Run `gofmt -l cmd internal`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/config ./internal/session ./internal/doctor ./internal/tui ./cmd/idxr`.
- [x] 7.2 Run `openspec validate several-corpora --strict` and `openspec validate --all --strict`.
