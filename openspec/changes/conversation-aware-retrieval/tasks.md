# Tasks

## 1. The relevance floor follows the model

- [x] 1.1 Add `search.FloorFor(model string) float32` with the table (`nomic-embed-text` 0.50, `qwen3-embedding` 0.30 initially, settled at 0.37 by 3.1, default 0.40), the longest prefix first when two overlap, and case-insensitive matching. Verify with unit tests for each prefix, a near-miss name, an unknown model, and two overlapping prefixes.
- [x] 1.2 Add `search.min_cosine` to the configuration: a number from 0 to 1, 0 the default meaning automatic, with validation, `--min-cosine`, `IDXR_MIN_COSINE`, the `config` search row, and `config set`. Verify the default, a written value, a negative value, a value above one, a non-number, and that the folder, chat, and other search settings are kept.
- [x] 1.3 Apply the effective floor where the session builds the engine: the setting when above zero, else `FloorFor` of the index's recorded model, or the active model when there is no index. Verify the chat and `ask` use it, and that a `--no-index` run on an index from another model disables the vector path (`search.VectorState`) instead of applying the floor to the wrong vectors.
- [x] 1.4 Add the floor to the existing embedding check in `idxr doctor`, inside the check's `detail` string, with the model and the source (setting, model table, or default), and flag a configuration model that differs from the index's. Verify the text and JSON reports for a known model, the override, an unknown model, and a mismatch, and that the report's field set is unchanged.

## 2. Calibration

- [x] 2.1 Add the calibration corpus: short notes in English, Indonesian, and Chinese, each with a paraphrase that shares no word with the answer and an unrelated question, using body passages and no heading-only chunks. Verify the corpus is read by a test and each note is at least one passage.
- [x] 2.2 Measure `nomic-embed-text` and `qwen/qwen3-embedding-8b` on the corpus with a small live check (skipped when the backend is not configured), and record the lowest paraphrase and highest unrelated score beside the table. Verify the floor for each model sits between them with a margin, and record a model that cannot be separated as a known limit.
- [x] 2.3 Add a unit test that pins the recorded margins to the table values, and make `internal/search/live_test.go` use `FloorFor` for the installed model instead of `DefaultOptions().MinCosine`; the calibration corpus is that test's corpus or a documented replacement. Verify the margin test fails when the table is set to 0.50 for qwen3, and the live test uses the model's floor.

## 3. The plain query form

- [x] 3.1 Measure `qwen/qwen3-embedding-8b` without a query instruction on the calibration corpus; record the lowest paraphrase 0.4368, the highest unrelated 0.3119, and settle the floor at 0.37.
- [x] 3.2 Remove the query-instruction path from the embedder, the interface, and the calibration; the question and the document use the same form, and the tests and the README use 0.37. Verify `grep -r EmbedQuery internal` finds nothing and the calibration tests pass.

## 4. Candidates before the cap

- [x] 4.1 Add `Result.Candidates` to the engine: the fused order, up to `MaxRerankPassages`, without `Cap` or MMR, while `Hits` and `Dropped` keep the capped, MMR-ordered set. Add `search.Select(ctx, hits, k)` for the cap-then-MMR order, which the search's own `Hits` use. Verify the candidates include a passage the old cap dropped, and `Hits`/`Dropped` are unchanged.
- [x] 4.2 Use the candidates in the ask service: append the search's deeper sources, re-rank them when the setting is on, apply `Cap` to the model's order, and take `TopK` as the sources; when the call is off or falls back, use the search's `Hits`. On the no-model path, use `Hits` before emitting `Retrieved`. Bound the re-rank input to the passages the window holds, and skip it when fewer than two fit. Verify a capped passage moves in, the fallback uses the search's capped order, the no-model answer lists at most `TopK`, and a small window still works.
- [x] 4.3 Update the evaluation suite: build its engine with the effective floor instead of 0.5, read `Candidates` for recall@6 and recall@20, keep the capped sources for citation precision, and refresh the baseline with `make eval-update`. Verify `make eval` passes, the baseline records the new values, and the live suite passes when the model is configured.
- [x] 4.4 Check the terminal panel, the outcome, and the JSON documents for the source and dropped counts after the pipeline change, including the no-model and promoted-passage cases. Verify the rendered counts and the `ask --json` fields, and add a test only where a count moved.

## 5. Follow-ups carry two questions

- [x] 5.1 Change the retrieval query to the current question plus the previous two, once each, de-duplicated; the combined text is left to `search.BuildMatch`'s existing `maxQueryLen` truncation, and filters stay on the current question. Verify unit tests for one, two, and three turns, a repeated question, and a filter.
- [x] 5.2 Pass the last two non-notice questions from the terminal chat and the last two stored questions from `ask --session` (`internal/conversation`), while the prompt keeps two exchanges. Verify the three-turn test and the session path.

## 6. Regression

- [x] 6.1 Add the two-turn fixture: an organisation page with a "Ketua" table row and a distractor page, a fake embedder at the measured cosines, and a fake chat. Verify the second answer cites the table row with a fake re-ranker that promotes it; verify the floor alone at 0.50 does not keep it (the table is the fourth candidate of the file); and verify the test fails with the caps applied to the fused order.
- [x] 6.2 Add the chain test: three turns over the fixture; the third retrieval uses the first two questions and still cites the organisation page.
- [x] 6.3 Check the real dialogue with the binary and the existing configuration, with `search.rerank` on: "what is ikagai?" then "who is the chairman?". Verify the second answer names the chairman and cites the table lines; with re-ranking off, record the known limit.

## 7. Documentation

- [x] 7.1 Update the README: the floor and its setting, the model table and calibration note, the caps after the re-rank, the two-question follow-up, the re-rank condition on the chairman case, and the evaluation baseline movement. Verify the documented commands (`idxr config set --min-cosine`, `idxr doctor`, `make eval`) run as written.
- [x] 7.2 Update the help text for `config set`, the search row, and the doctor floor line. Verify `idxr config --help`, `idxr config set --help`, and the help tests pass.

## 8. Integration checks

- [x] 8.1 Run `gofmt -l cmd internal`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, `go test -race ./internal/search ./internal/ask ./cmd/idxr`, and `make eval` (plus the live suite when the model is configured). Verify all pass.
- [x] 8.2 Run `openspec validate conversation-aware-retrieval --strict`, `openspec validate --all --strict`, and `openspec validate --archived --strict`. Verify all pass.

## Workflow follow-up

- Review the change before implementation.
- Apply the change, then archive it after review and verification.
