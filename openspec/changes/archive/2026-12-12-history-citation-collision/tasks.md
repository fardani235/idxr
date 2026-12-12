# Tasks

## 1. The prompt

- [x] 1.1 Add a test in `internal/llm` that a previous answer's `[1][2]` markers are removed from the built messages, while the current sources keep their numbers and the answer text remains.
- [x] 1.2 In `internal/llm/prompt.go`, strip bracketed numbers from each previous answer in `BuildMessages` and add the system-prompt sentence. Verify the test passes.

## 2. Documentation and checks

- [x] 2.1 Update the README "Follow-up questions" section: earlier answers are carried without their citation numbers, because the numbers are per turn.
- [x] 2.2 Run `make fmt-check`, `go vet ./...`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/llm ./internal/ask ./cmd/idxr`. Verify all pass.
- [x] 2.3 Run `openspec validate history-citation-collision --strict`. Verify it passes.
