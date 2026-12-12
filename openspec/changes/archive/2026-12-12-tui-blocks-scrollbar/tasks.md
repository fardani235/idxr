# Tasks

## 1. The blocks

- [x] 1.1 Add the input and question background colours to the theme, fill the textarea rows with the input block, and paint the submitted question as a full-width block. Verify no row is wider than the terminal and the answer is plain.
- [x] 1.2 Update the goldens that hold the styled question lines.

## 2. The scrollbar

- [x] 2.1 Reserve one column in the transcript and draw the scrollbar from the visible and total items, moving within a tall item.
- [x] 2.2 Reserve one column in the source body and draw the scrollbar from its offset and line count.
- [x] 2.3 Update the goldens and the tests that read transcript rows, so the bar column is not read as text.

## 3. Checks

- [x] 3.1 Run `make fmt-check`, `go vet ./...`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/tui`. Verify all pass.
- [x] 3.2 Run `openspec validate tui-blocks-scrollbar --strict`. Verify it passes.
