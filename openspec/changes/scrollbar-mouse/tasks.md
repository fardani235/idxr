# Tasks

## 1. The mouse

- [x] 1.1 Share the transcript's and the source view's bar state between drawing and hit testing.
- [x] 1.2 Handle a click on the thumb as a drag, a click on the track as a page toward the click, and a click elsewhere as nothing; scroll with the pointer on motion and end on release.
- [x] 1.3 Verify with a test that a track click moves the transcript and a thumb drag scrolls it, and that the drag ends on release.

## 2. Documentation and checks

- [x] 2.1 Say in the README that the track and the thumb take the mouse.
- [x] 2.2 Run `make fmt-check`, `go vet ./...`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/tui`. Verify all pass.
- [x] 2.3 Run `openspec validate scrollbar-mouse --strict`. Verify it passes.
