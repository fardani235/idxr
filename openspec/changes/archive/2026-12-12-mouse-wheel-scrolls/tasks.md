# Tasks

## 1. The wheel

- [x] 1.1 Enable `MouseModeCellMotion` in `App.View` and handle `tea.MouseWheelMsg` in `App.Update`: scroll the transcript or the source view, and never the input field. Verify with a test that a wheel turn moves the transcript and leaves the field and the recall unchanged.

## 2. Documentation and checks

- [x] 2.1 Add the mouse wheel to the README's Keys section and note the selection bypass key.
- [x] 2.2 Run `make fmt-check`, `go vet ./...`, `go test ./...`, and `IDXR_E2E=1 go test ./cmd/idxr`. Verify all pass.
- [x] 2.3 Run `openspec validate mouse-wheel-scrolls --strict`. Verify it passes.
