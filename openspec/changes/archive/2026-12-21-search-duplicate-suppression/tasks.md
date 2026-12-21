# Tasks

## 1. Fingerprint storage and schema upgrade

- [x] 1.1 Add normalized tokenization and deterministic MinHash sketch helpers for indexed file text, with fixed constants for 5-token shingles, 100 minimum tokens, 128 hashes, and the 0.80 similarity threshold; verify normalization, shingle boundaries, short-file refusal, determinism, and estimated Jaccard similarity with `go test ./internal/index -run 'Test.*Fingerprint|Test.*Sketch'`.
- [x] 1.2 Add the `file_fingerprints` table, raise the schema to version 6, and add a non-destructive migration that fills sketches from stored chunks without reading the folder or embedding; write sketches in the per-file transaction and rely on cascade deletion; update migration comments and schema-version assertions; verify upgrade, rewrite, deletion, and unchanged-chunk/vector behavior with `go test ./internal/index -run 'Test.*Migrat|Test.*Schema|Test.*Fingerprint'`.
- [x] 1.3 Add a bounded store read that returns sketches for candidate file paths and reports missing sketches without failing, with tests for present, missing, and read-only behavior; verify with `go test ./internal/index -run 'Test.*Fingerprint'`.

## 2. Search suppression

- [x] 2.1 Implement representative-centered duplicate grouping over fused candidates and file sketches: order files by their highest-ranked candidate with managed-folder and path tie-breaking, let the first ungrouped file with a sketch represent a group, add only later files similar to that representative, and return suppressed candidates in fused rank order; verify same document in multiple formats, shared boilerplate, identical short files, a similarity chain that does not group unrelated files, equal-rank tie-breaking, missing sketches, and keyword-only data with `go test ./internal/search -run 'Test.*Duplicate'`.
- [x] 2.2 Integrate suppression into `Engine.SearchQuery` after fusion and before `diversify`, `Result.Candidates`, and optional re-ranking; merge suppressed candidates with cap-dropped candidates by original rank; update result comments; verify existing search and diversity tests plus new tests for candidate bounds, dropped rank order, no vectors, and a `file:` filter selecting one copy with `go test ./internal/search -run 'Test.*Duplicate|TestCandidates|TestRetrieval'`.
- [x] 2.3 Verify `internal/ask` offers only representative-file candidates to re-ranking and keeps suppressed copies out of the prompt and citations; add a duplicate-files test with re-ranking enabled and verify with `go test ./internal/ask -run 'Test.*Duplicate|Test.*Rerank'`.

## 3. Transports, documentation, and integration

- [x] 3.1 Add integration tests for the search, ask, HTTP, and MCP paths with one document indexed in several formats: verify one source file, copies in `dropped`, unchanged document keys, and a `file:` filter selecting a named copy; verify with `go test ./internal/api ./internal/mcp ./internal/httpapi`.
- [x] 3.2 Update `README.md` and the API and MCP dropped-set wording for duplicate-file suppression, the fixed constants, and the version 6 index layout; verify documentation tests and command-level behavior with `go test ./cmd/idxr -run 'TestReadme|TestAPIDocuments'`.
- [x] 3.3 Run full verification: `gofmt -l cmd internal`, `go vet ./...`, `go test ./...`, race tests for `internal/index`, `internal/search`, `internal/ask`, and `internal/api`, `openspec validate search-duplicate-suppression --strict`, and `openspec validate --all --strict`; all commands must exit 0.

## Workflow follow-up

- Archive the change after implementation and review are complete.
