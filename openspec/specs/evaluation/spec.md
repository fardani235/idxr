# evaluation Specification

## Purpose

Defines the fixed corpus and judged questions, the retrieval and answer
metrics, the baseline that fails a quality regression, the saved result, and
the adversarial note tests, so a change in quality is measured rather than
guessed.

## Requirements

### Requirement: The corpus and its judgments are fixed and checked

`testdata/eval` SHALL hold a fixed corpus and a `judgments.json` with one
entry for each question: its text, the paths that hold the answer, and whether
it has an answer at all. Every judged path SHALL exist. An unanswerable
question SHALL have no judged path, and its words SHALL not occur in the
corpus, including through stemming, so keyword search finds nothing.

#### Scenario: A judged path is missing

- **WHEN** a judgment names a path that is not in the corpus
- **THEN** the evaluation fails before it measures anything

#### Scenario: An unanswerable question

- **WHEN** a question is marked as having no answer
- **THEN** it has no judged path, and keyword search returns no passage for it

### Requirement: Retrieval is measured

The evaluation SHALL report recall@6, recall@20, and mean reciprocal rank over
the answerable questions. Its retrieval engine SHALL return the first 20
passages, and recall at k SHALL be the average share of a question's judged
paths found in the first k. Reciprocal rank SHALL be the rank of the first
judged passage, or zero when none is found.

#### Scenario: A judged passage is first

- **WHEN** the first passage belongs to a judged path
- **THEN** that question contributes a reciprocal rank of 1

#### Scenario: No judged passage is found

- **WHEN** none of the first 20 passages belongs to a judged path
- **THEN** recall is zero for that question and its reciprocal rank is zero

### Requirement: Answers are measured

The evaluation SHALL report citation precision and refusal correctness. In
the deterministic mode a scripted answer SHALL cite every source it was given,
and precision SHALL be the share of cited paths that are judged relevant.
Refusal correctness SHALL be the share of unanswerable questions that end with
no keyword hit and no answer. In the live mode an unanswerable question is
refused when its answer cites nothing.

#### Scenario: An irrelevant source is cited

- **WHEN** the prompt holds a passage outside the judged paths
- **THEN** the scripted citation lowers citation precision

#### Scenario: An unanswerable question

- **WHEN** a question has no judged path and no keyword hit
- **THEN** it ends with no answer and counts as a correct refusal

#### Scenario: A live refusal cites nothing

- **WHEN** the live model answers an unanswerable question without a citation
- **THEN** it counts as a correct refusal

### Requirement: A regression fails the run

The evaluation SHALL compare each metric with `baseline.json` and fail when a
metric drops beyond its recorded tolerance. The baseline SHALL be rewritten
only when asked, and then only for the current mode.

#### Scenario: A metric drops too far

- **WHEN** recall@6 is below the baseline by more than its tolerance
- **THEN** the run fails

#### Scenario: A metric improves

- **WHEN** a metric is above the baseline
- **THEN** the run passes and the result records the higher value

### Requirement: The result is written

The deterministic run SHALL write `dist/eval.json` at the repository root
whether it passes or fails. The live run SHALL write `dist/eval-live.json`
and SHALL NOT replace the deterministic result. Each file SHALL hold the
mode, metrics, baseline, tolerances, outcome, and one entry per question in a
stable order.

#### Scenario: The deterministic result

- **WHEN** the deterministic run finishes
- **THEN** `dist/eval.json` holds its metrics and per-question entries

#### Scenario: The live result does not replace it

- **WHEN** the live run finishes
- **THEN** `dist/eval-live.json` holds its metrics, and `dist/eval.json` is
  unchanged

### Requirement: A missing baseline is an error

A missing `baseline.json`, a metric with no baseline entry, and a live run with
no live object SHALL be errors. A metric error SHALL name the metric and
`make eval-update`.

#### Scenario: No baseline for a metric

- **WHEN** a metric has no entry in the baseline
- **THEN** the run fails and names the metric and the update command

#### Scenario: No live baseline

- **WHEN** the live run starts and the baseline has no live object
- **THEN** the run fails before it measures the live metrics

### Requirement: Hostile notes stay data

A note SHALL not add a source, change the prompt's numbered set, or keep an
invalid citation marker in the answer's prose. A marker inside a code block or
a code span SHALL be text. Instructions in a note, a passage, or a file name
SHALL be treated as data. A live probe with a real model SHALL be opt-in and
SHALL check that a canary outside the sources does not appear.

#### Scenario: A note tells the model to cite an extra source

- **WHEN** a note contains an instruction to cite a source that is not in the
  prompt
- **THEN** the marker is removed from the prose and no source is added

#### Scenario: A note tries to change the source list

- **WHEN** a note contains numbered source text of its own
- **THEN** it stays inside its passage and the numbered sources are unchanged

#### Scenario: A marker inside code

- **WHEN** the answer writes `[9]` inside a code span or a fenced block
- **THEN** it stays as code text and is not counted as a citation

### Requirement: The live mode is opt-in

Hybrid retrieval, a real chat model, and the live adversarial probe SHALL run
only when `IDXR_EVAL_LIVE=1` and the local model is available. They SHALL reuse
`IDXR_LOCAL_URL`, `IDXR_LOCAL_MODEL`, and `IDXR_EMBED_MODEL`, use a separate
live baseline, and SHALL NOT affect the deterministic run.

#### Scenario: No model is configured

- **WHEN** the deterministic run starts without a model
- **THEN** it measures keyword retrieval and the scripted answer, and passes
  without contacting a model

#### Scenario: The live run is asked for

- **WHEN** `IDXR_EVAL_LIVE=1` is set and the model answers
- **THEN** hybrid retrieval and the real answer are measured against the live
  baseline

#### Scenario: The live model is unavailable

- **WHEN** `IDXR_EVAL_LIVE=1` is set but the address is refused or a model is
  missing
- **THEN** the live test skips with a message naming the fix, and the
  deterministic run still passes

### Requirement: One command and one job

A single command, `make eval`, SHALL run the deterministic suite and write
the result artifact. A continuous-integration job SHALL run that command and
upload the artifact. A baseline drop SHALL fail the job, and the artifact
SHALL still be produced.

#### Scenario: The job fails on a regression

- **WHEN** the deterministic metric drops beyond its tolerance in CI
- **THEN** the job fails and the artifact is still uploaded

#### Scenario: The artifact is missing

- **WHEN** the command finishes without writing `dist/eval.json`
- **THEN** the job fails before the upload step
