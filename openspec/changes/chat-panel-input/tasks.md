# Tasks

## 1. The field

- [x] 1.1 Replace the chat input with the `textarea` widget; remap its insert-newline binding to `alt+enter` and `ctrl+j`; handle `enter` in the chat update before the widget so it sends, and does nothing while an answer is being written; keep `ctrl+g`, `esc`, `ctrl+c`, `ctrl+s`, `ctrl+r`, and the prompt, placeholder, and 2000-character limit; draw the prompt once, on the first row, with the widget's prompt function. Extend the harness key helper with an `alt+` prefix. Test that `enter` sends, that `alt+enter` and `ctrl+j` start a second line, and that `ctrl+g` still opens the workspace screen.
- [x] 1.2 Make the field wrap and grow: compute the wrapped rows at the panel width, clamp to six, set the widget's height and width each frame, and scroll inside the field beyond that. Test a question longer than the width at 100 and at 80 columns, a question taller than the bound, that no row is wider than the terminal, and that the cursor is at the end of the text.
- [x] 1.3 Make the transcript yield the rows: subtract the field's rows from the transcript height each frame and let the anchor logic keep the top anchor. Test that a passage at the top of the window stays at the top while the field grows.

## 2. The recall

- [x] 2.1 Add the recall: a ring of this run's trimmed questions in the order they were asked, capped at 100, a draft index, `up` older and `down` newer while the field is focused, the draft saved on the first `up`, a repeated question kept once, and a reset on send. Test newest-first, the draft restored, the cap, the repeat, and a question with a line break.
- [x] 2.2 Keep the key routing unchanged: `pgup` and `pgdown` still page while the field is focused, and the transcript focus keeps its keys. Test both, that the recall writes no file, and that a second start of the tool holds no question from the first.

## 3. The panel

- [x] 3.1 Show one sentence under the input while an answer is being written, naming the key that stops it. Test that it appears, that it clears, and that the stop key still works.
- [x] 3.2 Align the rows: the filter line, the field, the hint row, and the status line start at the same column and are cut to the width, with the rule between the transcript and the input. Update the goldens in `internal/tui/testdata` and `cmd/idxr/testdata` and the end-to-end screens. The goldens are regenerated once, here, so the suite is red between task 1.1 and this task.

## 4. Documentation

- [x] 4.1 Update the README: the wrapping field, `alt+enter` and `ctrl+j`, the arrow recall, the paging keys, the waiting line, and that a filter value is one line. Check the anchors and the keys table.

## 5. Verification

- [x] 5.1 Run `gofmt -l cmd internal`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/tui ./cmd/idxr`.
- [x] 5.2 Run `openspec validate chat-panel-input --strict` and `openspec validate --all --strict`.
