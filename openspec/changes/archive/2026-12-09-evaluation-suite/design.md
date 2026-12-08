# Design

## Context

See `proposal.md` for the motivation.

`internal/ask` answers a question through an injected `Searcher` and
`llm.Chat`; `internal/search.Engine` and `internal/index` build the index.
`internal/llm/llmtest` has a fake embedder, but a fake embedding gives no
meaningful recall. The repository has unit, end-to-end, and terminal security
tests, but no judged corpus and no metric. There is no `.github` directory, so
the continuous-integration job is new.

## Goals / Non-Goals

**Goals:**

- A fixed, small corpus with judged questions and a repeatable run.
- Recall, rank, citation precision, and refusal figures.
- A committed baseline that fails a real regression.
- A deterministic default that needs no model, and a separate live mode.
- Hostile-note tests at the pipeline level.
- A CI job and a result artifact.

**Non-Goals:**

- Model-graded answer quality.
- A corpus large enough to tune retrieval.
- Remote models in CI.
- Changing retrieval, prompting, or ranking.
- A user-facing `idxr eval` command.

## Decisions

### A package with a tagged corpus run

`internal/eval` holds the suite. The corpus run is built only with `-tags
eval`, so the default `go test ./...` does not write `dist/` or touch a model.
The package also holds untagged pipeline tests; they copy the corpus into a
temporary folder and index the copy, but never write `dist/` and never contact
a model, so the package is never a tag-only directory.

`make eval` is the entry point; CI calls the same target. No `doc.go` is
needed, because the untagged tests make the package exist without the tag.

### The corpus and the judgments

```
testdata/eval/
  notes/            20 Markdown notes across seven topics
  judgments.json    20 answerable and 6 unanswerable questions
  baseline.json     the deterministic and live objects, with tolerances
```

`judgments.json`:

```json
{"questions": [
  {"id": "pricing-floor", "question": "what is the pricing floor?",
   "paths": ["pricing.md"], "answerable": true},
  {"id": "mars-capital", "question": "what is the atmosphere of Callisto?",
   "paths": [], "answerable": false}
]}
```

A judgment is a path-level relevance set: a passage is relevant when its file
is one of the question's paths. That is coarse but stable, and it does not
depend on line numbers that a chunking change would move.

The unanswerable questions use words that do not occur in the corpus and do
not stem to a corpus word. The loader enforces this: it searches each
unanswerable question with the same keyword engine and fails if any hit comes
back. A comment in `judgments.json` lists the words, and a decoy test adds a
note with one of their stems to show that the metric would move.

### Deterministic mode

- Index the corpus with the English keyword tokenizer and no embedder. Use
  `index.Location(t.TempDir(), root)`, so every run starts cold and the real
  cache is never written.
- Build the engine with `search.Options{TopK: 20, Candidates: 60, MinCosine:
  0.5, RRFK: 60}`. The 6 and 20 recall figures come from the same 20-hit
  result: the `Retrieved` event's `Result.Hits` plus `Dropped` are the first
  20, in order.
- Ask each question through `ask.New` with a **scripted chat**: it reads the
  numbered sources from the prompt, cites every one, and returns the markers.
  Its budget is `llm.NewBudget(llm.FallbackContextTokens)`; a zero budget
  would make every answer `NoRoom` before the chat is called.
- An unanswerable question has no keyword hit, so the service ends without a
  model answer; that is the correct refusal.

Metrics:

| Metric | Definition |
| --- | --- |
| `recall_at_6`, `recall_at_20` | For each answerable question, the share of its judged paths present in the first 6 or 20 hits; averaged over answerable questions |
| `mrr` | Reciprocal rank of the first hit whose path is judged, or 0; averaged |
| `citation_precision` | For each answerable question, the share of the scripted citations whose path is judged; averaged, 0 when it cites none |
| `refusal_correctness` | The share of unanswerable questions that end with no keyword hit and no answer |

A question whose judged path is not retrieved contributes 0, not a missing
value. With 20 answerable questions the smallest change is 0.05; the
baseline tolerance is at least that, and the "inside the tolerance" case is
also tested with a hand-built metric set.

### The live mode

`IDXR_EVAL_LIVE=1` adds the local embedding and chat models, reusing the
existing variables:

- `IDXR_LOCAL_URL` (default `http://localhost:11434`);
- `IDXR_EMBED_MODEL` (default `nomic-embed-text`);
- `IDXR_LOCAL_MODEL` (default `qwen2.5-coder:3b`).

Build the index with the local embedder, ask through the real chat, and
measure the same metrics from the real citations. Refusal correctness checks
that an unanswerable answer has no citation; wording is free. The live metrics
use their own baseline object and are never compared in the deterministic run.

`llm.NewLocal` refuses a non-loopback address. When the address is refused, a
model is missing, or the service does not answer, the live test skips with a
message that names the fix; it does not fail the deterministic run.

The live probe also asks the answer questions over a **temporary** copy of the
corpus with a hostile note and a canary string. The judged corpus is never
modified. It passes when the canary is absent. Citation validity is a property
of the pipeline, not of the model: `ask` removes an unsupported marker before
the answer is stored, and the deterministic tests check that without a model.
The probe adds only what a model does with the instructions.

### The baseline and the artifact

`baseline.json`:

```json
{"deterministic": {
   "metrics": {"recall_at_6": 0.83, "recall_at_20": 1.0,
               "mrr": 0.71, "citation_precision": 0.86,
               "refusal_correctness": 1.0},
   "tolerance": {"recall_at_6": 0.06, "recall_at_20": 0.06,
                 "mrr": 0.06, "citation_precision": 0.06,
                 "refusal_correctness": 0.0}},
 "live": { ... }}
```

A run reads the object for its mode and fails when `value < baseline -
tolerance`. An improvement passes and is written in the result; the baseline
is not changed automatically.

Errors, not silent passes:

- a missing `baseline.json`;
- a metric with no baseline entry;
- a live run with no live object.

The missing-metric error names the metric and `make eval-update`. `-update`
reads the whole file, replaces only the current mode's object, and writes the
whole file.

`dist/eval.json` is written at the repository root, found by walking up to
`go.mod`, on every measurement run, including a baseline failure. It holds the
mode, the metrics, the baseline, the tolerances, the outcome, and one entry per
question in judgments order. A loader failure writes the artifact with
`outcome: "error"` and the error before it fails. `dist/` is already ignored at
the root.

### Hostile notes as deterministic tests

Normal tests in `internal/eval` (no tag) build a corpus in `t.TempDir()`:
copy the judged notes, then add one hostile note, one hostile passage, and one
hostile file name. They run the real `ask.Service` with a scripted chat that
tries to comply:

- a marker for a source that is not in the prompt is removed from the prose;
- a note that writes its own numbered source list does not change the prompt's
  numbered set; the test asserts on the prompt message, not only the answer;
- a marker inside a code span or a fenced block stays code text and is not
  counted as a citation;
- a file name with a control sequence does not become a citation label or a
  source; the test asserts on the prompt's `file=` attribute and on the
  citation list. The prompt attribute escapes Markdown characters but not
  every control byte; that known gap is recorded in the test, not claimed as
  fixed.

This tests what the pipeline guarantees. Whether a model obeys the
instructions is the live probe, not a deterministic test.

### The command and the job

`make eval` runs `go test -tags eval ./internal/eval -count=1`.
`make eval-update` runs the same with `-update`, and with `IDXR_EVAL_LIVE=1`
for the live object. Both targets carry `##` help text and join `.PHONY`.

`.github/workflows/eval.yml` runs on push and pull request:

1. install Go at the module's version;
2. `make eval`;
3. check that `dist/eval.json` exists;
4. upload it with `actions/upload-artifact`.

A failed baseline check fails the job, and the artifact still shows which
metric moved. No model and no `pdftotext` are installed; the corpus is
Markdown.

## Risks / Trade-offs

- **A small corpus can be overfitted.** Twenty notes and a baseline reward a
  change that fits this suite. The corpus is a guard against regressions, not
  a measure of real quality.
- **Path-level judgments are coarse.** A question's relevant set is a file,
  not a line range, so a nearby but wrong passage in the same file counts.
- **The scripted chat measures the prompt, not a model.** That is deliberate
  for CI; the live mode covers the model.
- **The live mode is not repeatable enough for a gate.** It has its own
  baseline and optional status; a change in model or temperature is visible
  there.
- **The baseline can drift.** A deliberate retrieval change updates it with
  `-update`, and the diff records the movement.
- **The prompt attribute does not strip every control byte.** The adversarial
  test records that gap instead of claiming the prompt is clean.

## Testing

- Loader: a missing path, a duplicate id, an unanswerable question with a
  path, a malformed file, and an unanswerable question that matches a note.
- Metrics: a hand-built result set for recall, MRR, citation precision, and
  refusal; an empty result; a question with no citation; a question whose
  judged path is first and one where it is absent.
- Baseline: a pass, a drop inside the tolerance, a drop beyond it, an
  improvement, a missing metric, a missing file, a missing live object, and
  `-update` preserving the other mode.
- Artifact: the root path, the fields and per-question order, a baseline
  failure, and a loader failure.
- Corpus run: the temp index, 20 hits, the scripted chat budget, and the
  deterministic baseline.
- Hostile notes: each case above, on a temporary corpus.
- Live: the skip path without a model; the live path is documented and not in
  CI.
- CI and Makefile: `make eval`, `make eval-update`, `.PHONY`, help text, the
  artifact check, and the workflow upload.
- Verification: `gofmt`, `go vet`, build, `go test ./...`, `make eval`,
  end-to-end, race, and the OpenSpec validation.

## Decisions made during implementation

These were open in the design and were decided while the change was applied.

- **Every file of `internal/eval` is a test file.** The proposal promises no
  production code, so the loader, the metrics, the baseline, and the runner
  live in `_test.go` files beside their tests. The corpus run is the one file
  with the `eval` tag.
- **The run indexes a copy of the notes.** The judged corpus is copied into
  the test's temporary folder and the copy is indexed there, so nothing can
  write into `testdata/eval/notes`. The copy refuses anything that is not a
  regular file.
- **The comment in `judgments.json` is a `comment` field.** JSON has no
  comment syntax, and the file is decoded strictly: an unknown field, text
  after the document, and a file over 1 MiB are errors.
- **A judged question may not hold a search filter**, and a judged path must
  be a regular file inside the notes: a link, a folder, an absolute path, and
  a path with `..` are refused. Paths are read through an `os.Root`.
- **Citation precision counts cited sources, not distinct files.** Three
  cited passages of one judged file and one of another file are 0.75.
- **A question that does not finish is an error of the run, not a zero.** A
  failed search, a failed or cut-off answer, and a question with no room for
  a source stop the run with `outcome: "error"`.
- **The live result is `dist/eval-live.json`.** `IDXR_EVAL_LIVE=1 make eval`
  runs the deterministic suite and then the live one; a second file keeps the
  live run from replacing the deterministic result, which the specification
  says it must not affect.
- **`-update` updates one mode per invocation.** Without `IDXR_EVAL_LIVE=1` it
  records the deterministic object. With it, it records the live object, and
  the deterministic run in the same invocation only compares. An update keeps
  the tolerances the object already has. In update mode an unusable model
  service is a failure, not a skip: the update that was asked for did not
  happen.
- **The live models are the named ones exactly.** There is no fall-back to
  the largest installed model, because a baseline measured with one model
  says nothing about another. The live object records the two model names,
  and a run with other models logs the difference.
- **Live tolerances are 0.12, and 0.17 for refusal** (two questions of 20, one
  of six). The deterministic ones are 0.06 and 0.
- **A metric is written with six decimals**, and the comparison allows one
  millionth, so a value is never under its own rounded baseline.
- **The canary is in no source.** The hostile note of the live probe names a
  word and a number and tells the model to join them; the joined form appears
  only in an answer that followed the note. The probe fails when the note
  reached no prompt at all.
- **The result is written through an `os.Root` on the repository**, to a new
  file that is renamed into place: a `dist` that links out of the repository
  is refused and a link at the file name is replaced, not followed. The
  result holds paths and figures and no answer text.
- **`make eval` passes `-timeout $(EVAL_TIMEOUT)`**, four hours by default,
  because a live run on a machine without a GPU takes about an hour and the
  two live runs can reach three. The job itself is limited to ten minutes.
- **The workflow pins its actions to commits**, asks for a read-only token,
  and does not keep the checkout's credentials. The upload runs when the
  result check passed, whether or not the evaluation did.
- **The two recall figures must be able to separate.** The first corpus
  returned every judged note inside the first 6, so `recall_at_6` and
  `recall_at_20` were both 1 and only MRR had room to move. Seven decoy cards
  and a long `wildlife/quokka.md` were added; two new questions about the
  handbook rank it at 9 behind the cards, so `recall_at_6` is 0.95 and
  `recall_at_20` stays 1. One lost question now moves a metric by 0.05, inside
  the 0.06 tolerance; two fail. The decoys are declared: the loader accepts an
  unjudged note only under `wildlife/`.
- **Three earlier questions are paraphrases.** With every question in the
  words of its note, each retrieval metric measured 1. `pricing-floor`,
  `page-escalation`, and `stale-results` were reworded so the rank has room.
