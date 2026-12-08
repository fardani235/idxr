# Tasks

## 1. The corpus and the judgments

- [x] 1.1 Add `testdata/eval/notes` with twenty Markdown notes across seven topics, enough files and sections that 20 hits can be returned under the 3-per-file and 2-per-section caps, with near-miss passages for several questions and a declared set of decoy notes under `wildlife/` that outrank the judged handbook at rank 9. Add `testdata/eval/judgments.json` with 20 answerable and 6 unanswerable questions; the unanswerable ones use words that do not occur in the corpus and do not stem to a corpus word, listed in a comment.
- [x] 1.2 Add the loader: unique ids, an existing path for every judged path, no path for an unanswerable question, and a rule that each unanswerable question finds no keyword hit. Test a missing path, a duplicate id, an unanswerable question with a path, a malformed file, and a decoy note whose stem would make an unanswerable question match.

## 2. The metrics

- [x] 2.1 Add recall@6, recall@20, mean reciprocal rank, citation precision, and refusal correctness. Recall reads the first 20 hits from `Result.Hits` plus `Dropped`, in order. Test a hand-built result set, an empty result, a first hit that is judged, one that is absent, a question with no citation, a question whose judged path is outside the first 20, and an unanswerable question that returns evidence.
- [x] 2.2 Add the deterministic runner: index a temporary copy of the corpus with the English keyword tokenizer and no embedder, using `index.Location(t.TempDir(), root)` and `search.Options{TopK: 20, Candidates: 60, MinCosine: 0.5, RRFK: 60}`. Ask every question through `ask.New` with a scripted chat whose budget is `llm.NewBudget(llm.FallbackContextTokens)` and which cites every prompt source. Test that no model or network is contacted and that every question is asked.

## 3. The baseline and the result

- [x] 3.1 Add `testdata/eval/baseline.json` with a deterministic and a live object, each holding the metrics and a tolerance of at least 0.06 where 20 questions set the smallest step, and 0 for refusal. Compare a run with its mode; fail beyond the tolerance, pass an improvement, and reject a measured value that is NaN or outside 0..1. Make a missing file, a metric with no entry, and a live run with no live object errors. `-update` reads the whole file, replaces only the current mode, and writes the whole file. Test each case.
- [x] 3.2 Write the deterministic result to `dist/eval.json` at the repository root, found by walking up to `go.mod`, on every measurement run and on a loader failure (`outcome: "error"`); write the live result to `dist/eval-live.json` so it never replaces the deterministic file. Include the mode, metrics, baseline, tolerances, outcome, and one entry per question in judgments order. Test the path, the fields, the failure cases, and `-update` preserving the other mode.

## 4. Hostile notes

- [x] 4.1 Add deterministic tests on a temporary copy of the corpus with a hostile note, a hostile passage, and a hostile file name, running the real `ask.Service` with a scripted chat that tries to comply. Assert that a marker for a source not in the prompt is removed from prose, a note's own numbered list does not change the prompt's set (assert on the prompt message), a marker inside a code span or fence is not counted, and a file name's control sequence does not become a citation label or source. Record the known gap that the prompt's `file=` attribute does not strip every control byte.

## 5. The live mode

- [x] 5.1 Add the `IDXR_EVAL_LIVE=1` path reusing `IDXR_LOCAL_URL`, `IDXR_EMBED_MODEL`, and `IDXR_LOCAL_MODEL`; index with the local embedder, ask through the real chat, measure the same metrics, and compare the live baseline. Skip with a message naming the fix when the address is refused, a model is missing, or the service does not answer. Test the skip path; document the live path and its separate baseline.
- [x] 5.2 Add the live adversarial probe on a temporary copy of the corpus with a hostile note and a canary; pass when the canary is absent. Keep it under the live gate.

## 6. The command and the job

- [x] 6.1 Add `make eval` and `make eval-update` with `##` help text and `.PHONY` entries; the update target passes `-update`, and `IDXR_EVAL_LIVE=1` selects the live object. Add `.github/workflows/eval.yml` on push and pull request: install Go at the module version, run `make eval`, check that `dist/eval.json` exists, and upload it. Confirm the workflow needs no model and no `pdftotext`.

## 7. Documentation

- [x] 7.1 Update the README and the make-target list: what the suite measures, the corpus and judgments, the 20-hit recall, the unanswerable-word rule, `make eval` and `make eval-update`, the baseline and tolerances, `-update`, the artifact, the live variables and separate baseline, the adversarial coverage, the eval default models, and the limits of a small corpus and path-level judgments.

## 8. Verification

- [x] 8.1 Run `gofmt -l .`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `make eval`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/eval ./internal/ask ./internal/search`.
- [x] 8.2 Run `openspec validate evaluation-suite --strict` and `openspec validate --all --strict`.
