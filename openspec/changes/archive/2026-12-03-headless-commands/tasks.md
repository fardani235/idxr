# Tasks

## 1. One shared setup

- [x] 1.1 Create `internal/session` with `Options`, `Session`, `Open`, `Close`, and a typed egress error. Move the folder checks, the index open, the model client construction, and the egress rule out of `internal/tui`. Verify with unit tests for a configured folder, a missing configuration, a folder that contains the cache, and an unconfirmed remote configuration.
- [x] 1.2 Rewire the terminal to open a session instead of its own copies, keeping the screen state, the counts, and every message. Verify `go test ./internal/tui` passes with no edit to the tests, `git diff --exit-code internal/tui/testdata` is empty, and `IDXR_E2E=1 go test ./cmd/idxr` passes.

## 2. Command line

- [x] 2.1 Dispatch `index` and `ask` when they are the first argument, and keep every other first argument as the interactive folder. Add per-command help and usage errors. Verify with unit tests: each subcommand reaches its handler, a folder argument still opens the interface, an unknown flag and an extra argument exit 2.
- [x] 2.2 Add the exit status mapping and a context that cancels on SIGINT and SIGTERM. Verify with unit tests for each status, and a process test that sends SIGINT and observes 130.

## 3. Index command

- [x] 3.1 Implement the text form: one summary line on standard output, one line per problem on standard error, and no output inside the folder. Verify with a temporary folder holding two notes and a PDF without a text layer: the summary counts are correct, stdout holds the summary only, and the status is 0. A second run reports the files as unchanged.
- [x] 3.2 Implement `--json` for `index`. Verify that standard output holds exactly one document whose keys match the design, `version` is 1, and `error` is empty on success.

## 4. Ask command

- [x] 4.1 Take the question from the argument, or from standard input when it is not a terminal; a terminal with no argument is a usage error. Bring the index up to date by default and honour `--no-index`. Verify with a temporary folder and a fake local backend: the piped question is used, the default run indexes first, and `--no-index` on an unindexed folder exits 1.
- [x] 4.2 Implement the text form: the answer, then one numbered citation line per source, with warnings on standard error. Verify the statuses: answered 0, no passage 3 with empty stdout, no chat model 1, model failure 1, cut-off answer 0 with a warning.
- [x] 4.3 Implement `--json` for `ask`. Verify the document carries the question, outcome, mode, answer, citations with path, locator, heading and text, warnings, and model, and that a failure carries `error` with a non-zero status.

## 5. Safety and interruption

- [x] 5.1 Verify that both commands refuse an unconfirmed remote configuration with a message that names the setup screen, refuse a folder that contains the cache or configuration directory, and write nothing inside the folder. Verify by inspecting the folder before and after each refusal.
- [x] 5.2 Verify interruption: SIGINT during `index` exits 130, the JSON document has `cancelled` true, and a later `ask` still answers from the previous index. SIGINT during `ask` exits 130 and, with `--json`, carries the partial answer in the document only. Verify with a process test.

## 6. Documentation and full verification

- [x] 6.1 Add a non-interactive section to `README.md`: both commands, the pipe example, `--json`, the exit status table, and the requirement to run setup once. Verify every command in the section runs as written on this machine.
- [x] 6.2 Add a headless end-to-end test in `cmd/idxr` that needs no terminal: build the binary, index a fixture folder, ask through a fake local backend, and check the answer, the citations, and the exit status.
- [x] 6.3 Run `gofmt -l .`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `openspec validate headless-commands --strict`. Verify all pass.

## 7. Review findings

- [x] 7.1 A rebuild waits for a run that writes the index: it takes the write lock after releasing the open lock, rechecks the schema, and can be interrupted through the command context. Verify with a test that holds the write lock, sees the rebuild wait, cancels a second wait, and then sees the rebuild finish.
- [x] 7.2 `ask --no-index` refuses a zero-byte index file before it is opened, so a run that may not write does not fill it. Verify with a test that creates the empty file, expects `ErrNoIndex`, and finds the file still at zero bytes.
- [x] 7.3 A backend that quotes the key in a streamed error event does not get the key into the message. Verify with the fake server's streamed error and a test that checks the message.
- [x] 7.4 The fail-closed confirmation is tested: when the record cannot be written, the configuration is refused and no client is built. Verify with a session test.
- [x] 7.5 The specification and proposal record the behaviors added during implementation, including the `cited-chat` delta for the confirmation rule. Verify with `openspec validate headless-commands --strict`.

## Workflow follow-up

- Archive the change after review and after the tasks are complete.
- The next change adds command-line configuration so a first run no longer needs a terminal setup. Do not add it here.
