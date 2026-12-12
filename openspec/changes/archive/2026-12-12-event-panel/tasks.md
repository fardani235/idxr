# Tasks

## 1. The event log and the panel

- [x] 1.1 Add an `eventLog` to `App` (a capped slice of `note`, with an unread count), move `App.pending` into it in `openChat`, and keep `App.notice` in the transcript.
- [x] 1.2 Render the docked panel above the rule, hidden by default, toggled with `ctrl+x`; shrink the transcript so it keeps `minTranscriptRows`; show the newest lines and a count of earlier ones; show the unread count in the hint row while hidden.
- [x] 1.3 Verify with tests: repeated indexing leaves the transcript unchanged and fills the log; `ctrl+x` shows and hides the panel; the unread hint appears and clears; a session disclosure stays in the transcript. Update the goldens that held the old indexing notice.

## 2. Documentation and checks

- [x] 2.1 Add `ctrl+x` and the event panel to the README's Keys section.
- [x] 2.2 Run `make fmt-check`, `go vet ./...`, `go test ./...`, and `IDXR_E2E=1 go test ./cmd/idxr`. Verify all pass.
- [x] 2.3 Run `openspec validate event-panel --strict`. Verify it passes.
