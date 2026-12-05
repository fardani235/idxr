# Tasks

## 1. The token layer

- [x] 1.1 Add the `Counter` interface and the `Estimate` implementation: a letter or a space at three per token, a digit or an ASCII punctuation mark at one, every other rune at one and a half, rounded up, plus one. Verify against a table of English, Indonesian, CJK, emoji, and mixed texts that the estimate is not below the model's count, and that it overcounts ASCII prose and the measured tables of numbers and JSON.

## 2. The context window

- [x] 2.1 Resolve the window in this order: a positive `chat.context_tokens`, the local service's `/api/show` (`model_info` key ending in `.context_length`), a small table of known remote model prefixes, then 8192. Carry the window and the reserve in `llm.Chat`. Verify each source and the fallback, the doctor's window and source line, and that a local model smaller than 8192 is used as reported.
- [x] 2.2 Add `chat.context_tokens` to the configuration: the file, `--context-tokens`, `IDXR_CONTEXT_TOKENS`, `idxr config`, `idxr config set`, and validation. Verify 0 is shown as automatic, a positive number is used, and a negative number is rejected with the setting named.

## 3. The prompt budget

- [x] 3.1 Build the budgeted prompt: reserve the answer (`clamp(context/4, 512, 4096)`), count the system rules and the question, share the rest between the history and the sources, admit newest history first, admit the highest-ranked sources, drop the lowest source and then the oldest exchange, and never cut a passage. Verify the drops with controlled passage sizes, a small window, and the no-room outcome when no passage fits.
- [x] 3.2 Make the prompt set the citation set: number only the prompt sources, check citations against their count, carry those hits in the `Retrieved` event, and show only them in the rail and the `ask` document. Verify a dropped source has no number, is not cited, and is not shown.

## 4. The request, the cost, and the interface

- [x] 4.1 Set the request limits: `num_ctx` to the window and `num_predict` to the reserve for the local service, and `max_tokens` to the reserve for the API endpoint. Verify both request bodies with the fake servers.
- [x] 4.2 Show the cost: an answer note in the TUI, a standard-error line and the `prompt_tokens`, `context_tokens`, `answer_tokens`, `sources_used`, and `sources_dropped` keys in the `ask` document, and the window and source in the doctor. Verify the note, the document keys, and the doctor line; verify a count is named as an estimate.

## 5. Documentation and verification

- [x] 5.1 Update the README: the token budget, the context setting and its automatic sources, the answer reserve, the dropped sources, and the `ask` document keys.
- [x] 5.2 Run `gofmt -l .`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, `go test -race ./internal/llm ./internal/ask ./internal/config ./internal/tui`, and `openspec validate token-budgeting --strict`. Verify all pass.

## Workflow follow-up

- Archive the change after review and after the tasks are complete.
- The next change is W2.11, language-aware full-text search. Do not add an exact tokenizer, a per-question budget setting, a prompt cache, or an index schema change here.
