# Tasks

## 1. One locator

- [ ] 1.1 Add `Locator()` to `index.Hit`, returning `line 14`, `lines 14-38`, or `page 12` with a hyphen. Switch the prompt source builder and the terminal display to it, keeping the en dash on screen. Verify `go test ./...` passes and every recorded screen is unchanged (`git diff --exit-code internal/tui/testdata`).

## 2. The ask package

- [ ] 2.1 Create `internal/ask` with `Searcher`, `Request`, `Event`, `Outcome`, `Service`, and a package comment stating the boundary rule: no sentences, no styling, no terminal types. Verify with `go vet ./internal/ask` and a test that builds the service.
- [ ] 2.2 Move the retrieval query, source numbering, prompt assembly, streaming, and citation processing into `Answer`, keeping the event order and the cancellation checks. Verify with a fake searcher and a fake chat: exactly one `Retrieved` before the tokens, and no token after the context is cancelled.
- [ ] 2.3 Implement each outcome in the design table: `SearchFailed`, `NoPassages`, `NoModel`, `ModelFailed`, `ModelEmpty`, and `Answered` with `Stopped`, `TooLong`, and `Err`. Verify with one unit test per row of that table.
- [ ] 2.4 Verify that the retrieval query uses `Request.Previous` while `Request.History` reaches the prompt unchanged, including the case where they differ. Verify with a test that records the query and the messages.

## 3. Rewire the terminal

- [ ] 3.1 Replace the pipeline in `internal/tui/chat.go` with an adapter that builds the request from the transcript, forwards events into the existing channel, and maps the outcome to the existing bodies and notes. Verify `go test ./internal/tui` passes with no edit to the tests and no change to the golden files.
- [ ] 3.2 Remove the moved code and the helpers it leaves unused from `internal/tui`. Verify `go vet ./...` and that the recorded screens still match.
- [ ] 3.3 Confirm that the generation counter, the cancel function, and the "partial text stays" rule are unchanged. Verify with the existing stop-after-two-tokens test and one program-level run.

## 4. Verification and cleanup

- [ ] 4.1 Run the full suite: `go test ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `gofmt -l .`, and `go vet ./...`. Verify all pass.
- [ ] 4.2 Run the end-to-end tests: `IDXR_E2E=1 go test ./cmd/idxr`. Verify all pass and that no recorded screen changed.
- [ ] 4.3 Confirm that no user-visible text moved: `git diff` shows no change under `internal/tui/testdata`, and no change to the system prompt, the note strings, or the key handling.

## Workflow follow-up

- Archive the change after review and after the tasks are complete.
- The next change adds the headless command on top of `internal/ask`. Do not add command-line flags here.
