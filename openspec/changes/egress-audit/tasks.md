# Tasks

## 1. The egress package

- [x] 1.1 Add `internal/egress` with the entry and a writer: `egress.log` in the state directory, `O_APPEND`, chmod 0600 on every open for writing, and an `egress.lock` around the size check, the rotation, and the append. Verify the fields, the mode on a file that existed wider, the line form, and that no question or passage text appears.
- [x] 1.2 Add the rotation at 1 MiB to `egress.log.1`, replacing the previous `.1`. Verify with a small cap in a test.
- [x] 1.3 Add the reader for the last five entries, from the current file and the previous when the current holds fewer, oldest first; skip and count a damaged line; report a file that exists but cannot be opened; open read-only, change no mode, and create no state directory. Verify six entries across the two files, an empty log, an absent log, a damaged line, and an unreadable file.
- [x] 1.4 Make a write failure a no-op for the request: a read-only state directory or a full disk SHALL NOT fail the answer or the index run. Verify with a test that makes the write fail.

## 2. The wiring and the locality

- [x] 2.1 Build the log in `session.Apply` with the state directory and `session.WorkspaceAt(cfg, root, "")`; offer `ChatRecorder()`, nil unless the chat backend is remote, and an indexer view set only when embeddings are remote; the terminal chat (`internal/tui/chat.go`) and `ask` (`cmd/idxr/ask.go`) use `ChatRecorder()`, and the session's indexer uses the embedding view. Wrap the search engine's query embedding, so the retrieval query is recorded as an `embed` line of one text with no question hash. Verify a local chat with remote embeddings writes only the embedding lines; a `--folder` run outside the workspaces records no workspace name, and one on a workspace's folder records that workspace.
- [x] 2.2 Record only a request to the configured remote endpoint; skip one whose host is loopback; keep the local client out by construction. Verify the loopback case and the local chat.

## 3. The ask records

- [x] 3.1 Record a chat request after the prompt is fitted, after the check that a source fits, immediately before `Stream`: the hash of the cleaned question, the sources used, the prompt tokens, the model, and the endpoint. Verify the fields and that a question ending `NoRoom` writes no line.
- [x] 3.2 Add `llm.RerankTokens`, make `RerankFits` call it, and record a rerank request before the call: the candidates, the tokens, the question hash, the model, and the endpoint. Verify the fields and the helper.

## 4. The index record

- [x] 4.1 Record each embedding batch before it is sent: the text count, the estimated tokens, the model, and the endpoint, with no question hash. Verify with the fake service and a recorder, including a batch that is rejected as too large and sent in smaller pieces, and the search engine's query embedding as a batch of one text, also with no question hash.

## 5. The doctor check

- [x] 5.1 Add the egress check to the report: the last five entries, oldest first, with the time, workspace, endpoint, model, kind, and counts; no hash and no text. Verify the text and JSON reports, a six-entry log across both files, the absent log, the empty log, a damaged line, and an unreadable file as a warning.
- [x] 5.2 Add the egress log to the report's check list without changing the report's fields, and update the README's doctor table, its "ten checks" count, and the sample report and summary. Verify the field set and the text.

## 6. Documentation

- [x] 6.1 Add a README section: what is logged, what is not, the file and its mode, the cap, the workspace, and the doctor line. Verify the documented commands and output.
- [x] 6.2 Update the "What leaves the machine" section to point at the log, and note that the confirmation is URL-based while the log skips loopback hosts. Verify the text.

## 7. Integration checks

- [x] 7.1 Run `make fmt-check`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/... ./cmd/idxr`. Verify all pass.
- [x] 7.2 Run `openspec validate egress-audit --strict`, `openspec validate --all --strict`, and `openspec validate --archived --strict`. Verify all pass.

## Workflow follow-up

- Review the change before implementation.
- Apply the change, then archive it after review and verification.
