# Proposal

## Why

Retrieval and answer changes are judged by unit tests and by reading a few
answers, not by a measured quality. There is no fixed corpus with known
relevant passages, no recall or rank figure, and no record of whether a
change improved or regressed the prompts. The adversarial tests that exist
check terminal control sequences; they do not check whether a note's
instructions can add a source or a citation.

## What Changes

- **A fixed corpus and judgments.** A small corpus of notes lives under
  `testdata/eval`, with a `judgments.json` that names, for each question, the
  paths that hold the answer, and marks the questions that have none. A test
  checks that every judged path exists.
- **One evaluation command.** `make eval` runs a test-only package under
  `internal/eval` with the `eval` build tag. It indexes the corpus, asks every
  question, and writes `dist/eval.json`.
- **Four metrics.**
  - recall@6 and recall@20: the share of a question's judged paths found in
    the first 6 and first 20 passages;
  - mean reciprocal rank: the rank of the first judged passage, averaged;
  - citation precision: with a scripted answer that cites every source it was
    given, the share of cited paths that are judged relevant;
  - refusal correctness: questions with no judged path must end with no
    evidence and no model answer.
- **A baseline with tolerances.** `testdata/eval/baseline.json` records the
  deterministic metrics and how far each may drop. A run fails when a metric
  drops beyond its tolerance, and writes the result either way.
- **Deterministic CI.** The default run is keyword-only, uses a scripted chat,
  needs no model, and is what a continuous-integration job runs; the job
  uploads `dist/eval.json` as an artifact. Hybrid retrieval and a real model
  are an opt-in mode (`IDXR_EVAL_LIVE=1`) with their own baseline, and are not
  part of CI.
- **Hostile notes as tests.** Deterministic tests place instructions in a
  note, in a source passage, and in a file name, and check that the note stays
  data: it cannot add a source, change the prompt's numbered set, or keep an
  invalid citation marker. A live probe with a real model is the opt-in check
  that wording alone changes.

Out of scope: an model-graded answer-quality score, a large corpus, remote
models in CI, per-pull-request model downloads, and any change to retrieval,
prompting, or ranking.

## Capabilities

### New Capabilities

- `evaluation`: the fixed corpus and judgments, the metrics, the baseline
  gate, the artifact, the adversarial tests, and the live opt-in.

### Modified Capabilities

None.

## Impact

- New `testdata/eval` corpus, `judgments.json`, and `baseline.json`.
- New `internal/eval` test package (`eval` build tag) and deterministic
  adversarial tests.
- `Makefile`: an `eval` target.
- `.github/workflows/eval.yml`: the deterministic job and artifact upload.
- `README.md`: what is measured, how to run it, how the baseline is updated,
  and what the live mode needs.
- No production code, no schema change, and no new dependency.
