# Design

## Context

See `proposal.md` for the motivation. The current pipeline is:

- `search.Engine.SearchQuery` builds the keyword match for the index's recorded
  tokenizer, ranks the vectors with `MinCosine` as the floor, fuses the two
  rankings, applies `search.Cap` (two passages of one section, three of one
  file), orders the kept passages with maximal marginal relevance, and returns
  `TopK = 6` (`internal/search/diversity.go:144,162`).
- `ask.Service.Answer` then re-ranks the six returned hits when the setting is
  on, builds the prompt from them, and drops what does not fit the window.
- The retrieval query is the current question plus the previous question
  (`llm.RetrievalQuery`); the prompt carries the previous two exchanges.
- The floor is `MinCosine: 0.5` in `search.DefaultOptions`. The archived design
  of the retrieval work records that 0.5 was checked on `nomic-embed-text`:
  paraphrases 0.56 to 0.64, unrelated 0.38 to 0.43, and that it needs
  re-checking for another embedding model.
- The evaluation suite builds its own engine with `MinCosine: 0.5, TopK: 20`
  (`internal/eval/suite_test.go:45`) and never goes through the session, so it
  is a second, independent floor today. `make eval` is the quality gate.

Measured on the workspace the report came from, with `qwen/qwen3-embedding-8b`:

- For `who is the chairman? what is ikagai?` the vector scores are 0.5536
  (lines 1-4), 0.5196 (13-30), and 0.4739 (61-92, the section with the
  "Ketua" table). With the 0.5 floor only the first two are vector hits.
- The file keeps 1-4, 13-30, and 153-169; the table, 61-92, is dropped by
  `MaxPerFile = 3`.
- Even with the floor below 0.4739, so the table is a vector hit, its fused
  score is 0.0300, behind 153-169 (0.0313) and 128-148, 31-36, and 5-12 above
  it. The cap still keeps the first three. The floor alone is not enough; the
  caps must see the re-ranked order.
- `idxr ask 'who is the chairman? folder:Web'` exits 3 (nothing relevant):
  about 0.40 at best, no keyword match because the page says "Ketua", not
  "chairman".
- Near-verbatim Chinese questions scored 0.60 to 0.83 and worked. The model
  answered precisely in Indonesian, Chinese, and Arabic when the passage was in
  the prompt, including across languages.

The evaluation suite, its baseline, and the live floor test are part of this
change because the floor and the candidate contract move. `make check` does not
run `make eval`; the verification must.

## Goals / Non-Goals

**Goals:**

- The floor follows the vectors' model, with a setting override, and the
  evaluation suite and the live test use the same rule.
- The re-ranker sees the candidates before the caps; the no-model path and the
  evaluation suite get the same capped source set.
- A chain of follow-ups keeps the subject of the file the conversation is
  about, when re-ranking can order the passages.
- No index change: no re-embedding, no schema change.

**Non-Goals:**

- Reworking the chunker. Heading-only chunks can score high on unrelated
  questions; that is a separate index-quality issue.
- Raising `MaxPerFile` or changing the rerank default.
- A learned or purely relative floor. Without an absolute floor an unrelated
  question keeps its best hit.
- A conversation-aware file boost that works without re-ranking. This change
  records the limit; a boost is a later change if it is needed.

## Decisions

### The floor follows the vectors' model

`search.FloorFor(model)` maps a model name to a floor. The table is keyed by
the name prefix, the longest match first when two prefixes overlap, in the same
style as the known context windows:

| Model prefix | Floor | Basis |
| --- | --- | --- |
| `nomic-embed-text` | 0.50 | the value validated in the earlier retrieval work |
| `qwen3-embedding`, `qwen/qwen3-embedding` | 0.37 | settled by the calibration on the plain form; see the recorded decisions, item 8 |
| anything else | 0.40 | a middle value for an unknown scale |

`search.min_cosine` above zero overrides the table. The **index's recorded
model** is the authority, because its vectors are the ones being scored; the
active configuration model is used only when there is no index. The engine
reads `store.Embedding().Model` when a question is asked. The indexer, not the
session, re-embeds when the identity changes (`internal/index/indexer.go:843`);
a run with `--no-index` on an index from another model has its vector path
disabled by `search.VectorState` (`internal/search/search.go:121`), so no floor
is applied against the wrong vectors. `idxr doctor` names the index's model and
the floor, and flags a configuration model that differs from it.

The table needs calibration, not a guess. The calibration corpus is short notes
in English, Indonesian, and Chinese, each with a paraphrase that shares no word
with the answer and an unrelated question. For each shipped embedding model the
lowest paraphrase and the highest unrelated score are measured; the floor sits
above the unrelated score and below the lowest paraphrase, with a margin. A
model that cannot be separated is recorded as a known limit instead of being
forced. `internal/search/live_test.go` is the existing live check and uses
`FloorFor` for the installed model after this change, so there is one live rule,
not two.

### Candidates before the cap, cap after the re-rank

`SearchQuery` gains `Result.Candidates`: the fused order, up to
`MaxRerankPassages` (20), without `Cap` or MMR. `Result.Hits` and
`Result.Dropped` keep their current meaning (the capped, MMR-ordered set) for
callers that do not re-rank, including the evaluation suite.

`diversify` is now `Select`: it applies `Cap` and then MMR to the fused
order, and `Engine.Select` exposes the same order. The ask service then:

1. takes `Candidates`, or `Hits` when the searcher returns none, and appends
   the search's sources that lie beyond the candidates, so a long file cannot
   shrink the source list below the chat's six;
2. re-ranks that list when the setting is on; the call uses only the passages
   the window holds, and is skipped when fewer than two fit;
3. when the call succeeds, applies `Cap` to the model's order and keeps the
   first `TopK` (6). The MMR order is not applied, because it would undo the
   model's order;
4. when the call is off or falls back, `Hits` stays the search's capped,
   MMR-ordered set from the full fused list.

The no-model path uses `Hits` before it emits `Retrieved`, so the panel and the
JSON never show twenty uncapped passages.

The alternative, raising `MaxPerFile`, keeps the fused order and lets a long
file fill the prompt. The candidate step gives the decision to the model and
keeps the diversity rule.

The evaluation suite builds its engine with the default options, so the floor
follows the model in a live run and no floor applies in the keyword-only
deterministic run. It reads `Event.Candidates` for recall@6 and recall@20,
which is what its spec already requires ("the first 20 passages"), keeps the
capped sources for citation precision, and its baseline is refreshed after
measurement. `make eval` runs in the verification.

### The retrieval query carries the previous two questions

`ask.Request.Previous` becomes the last two questions, newest first, and
`llm.RetrievalQuery` joins them with the current question, dropping an exact
repeat. The combined text goes through `search.BuildMatch`, which already
truncates at `maxQueryLen` (4096); `RetrievalQuery` does not trim. The terminal
chat passes the last two non-notice questions; `ask --session` loads the last
two from the stored conversation (`internal/conversation`). The prompt still
carries the previous two exchanges. Filters are parsed from the current question
only.

Two questions, not the answer text: an answer is long and its wording is the
model's, while the questions are short and name the subject. Three turns is the
first case the current single question fails: `and the secretary?` would
otherwise retrieve against `who is the chairman?` alone.

The chairman case needs the re-ranker: with it off, the fused order keeps the
three passages before the table and the cap drops it. The requirement and the
README name that condition. A file boost that works without re-ranking is a
later change.

## Risks / Trade-offs

- **A lower floor admits noise.** → The calibration floor sits above the
  unrelated scores; the re-ranker orders the rest; the model can still say the
  notes do not cover the question.
- **Heading-only chunks score high on unrelated questions.** → Out of scope;
  the calibration corpus uses body passages and the risk is recorded. The
  floor requirement promises only that a passage below the floor is not a
  source, not that every unrelated question returns nothing.
- **The follow-up depends on re-ranking.** → Stated in the requirement, the
  README, and the manual check. Rerank-off users keep the current behavior.
- **The re-rank request may not fit a small window.** → The call uses only the
  candidates that fit and is skipped when fewer than two do; on fallback the
  search's capped order is used.
- **The evaluation baseline moves.** → The change updates the options and
  refreshes the baseline with `make eval-update`; the plan records the new
  values rather than assuming no movement.
- **The two-question query can drift.** → Only two questions, newest first,
  once each; the current question still leads the text.

## Open Questions

None. The calibration recorded the floor for each model in the table and in
`search.Calibrations`, and a unit test pins the two together.

## Decisions recorded during implementation

These are the points where the implementation had to choose. Each was decided
without asking, and is recorded here with its reason.

1. **The floor is resolved when a question is asked, not when the session
   builds the engine.** The session passes `search.min_cosine` to the engine
   (`Options.MinCosine`, 0 meaning automatic), and the engine reads the index's
   recorded model in the same read that decides whether the vector path can
   run. A session that re-embeds its index with another model is then searched
   with the new model's floor without rebuilding the engine. `Engine.Floor` and
   `Session.Floor` report the value, the model, and the source.
   `search.DefaultOptions().MinCosine` is therefore 0, not 0.5.
2. **After a successful re-rank only the caps apply; the diversity order (MMR)
   does not.** The requirement says the sources are "the first passages that
   pass [the caps], in that order", and MMR orders by the fused score and would
   undo the model's order. `search.Cap` is applied to the model's order and the
   first `TopK` are the sources. `search.Select` and `Engine.Select` exist for
   the cap-then-MMR order and are what the search runs over its fused list.
3. **When re-ranking is off or falls back, the sources are `Result.Hits` as
   the search returned them**, not `Select` over the 20 candidates. `Hits` is
   the capped, MMR-ordered set computed from the whole fused list (up to 120
   passages); recomputing it from the first 20 could return fewer sources when
   one file fills the candidates. Rerank-off behavior is unchanged. The
   no-model path uses the same `Hits`, so it never lists uncapped passages.
4. **The search's own sources that lie past the 20 candidates stay in the pool
   behind them.** With one long file filling every candidate, the re-ranked
   sources would have dropped from six to three. The call orders the candidates;
   the deeper sources follow in the search's order, and the caps then apply to
   the whole list.
5. **The re-rank request that does not fit is shortened, not refused.** The
   largest prefix of the candidates that fits the window is sent. When fewer
   than two fit, no call is made and the code is `failed`, as it was for a
   request that did not fit.
6. **`ask.Event` carries `Candidates` beside `Result`.** `Result.Candidates`
   is cleared before the event is emitted, so no caller shows uncapped
   passages by mistake; the evaluation suite reads `Event.Candidates` for
   recall and the reciprocal rank.
7. **The evaluation engine uses `search.DefaultOptions()`.** Its sources are
   the chat's capped six and its floor is automatic. Recall@6, recall@20, and
   MRR are read from the candidates. Measured: recall@6 0.95, recall@20 1, and
   MRR 0.890556 did not move; citation precision moved from 0.30635 to
   0.451667 because the scripted answer cites every source and there are now
   at most six. The deterministic baseline was refreshed.
8. **Calibration results (2026-12-11), and the settled table.**
   - `qwen/qwen3-embedding-8b` through the configured API endpoint, with the
     questions embedded as documents are: lowest paraphrase 0.4368, highest
     unrelated 0.3119 over English, Indonesian, and Chinese. The floor is
     **0.37**: 0.058 above the highest unrelated score and 0.068 below the
     lowest paraphrase. The endpoint's scores move by a few thousandths
     between runs.
   - The same model with its documented query instruction: lowest paraphrase
     0.3521, highest unrelated 0.2825. The instruction lowered the paraphrases more
     (0.0847 against 0.0294), leaving a gap of 0.0696 against 0.1249 for the
     plain form. The model is asked as a document is; the instruction is not
     used, and the requirement that asked for it was removed.
   - `nomic-embed-text` (local): English separates, lowest paraphrase 0.5781
     against highest unrelated 0.4664, and keeps 0.50. **Indonesian and
     Chinese cannot be separated**: unrelated questions reach 0.77, above
     paraphrases at 0.61. This is recorded as a known limit in
     `search.Calibrations` and the README, and the floor is not forced.
   - The unknown-model default stays 0.40. It is not measured, and the README
     says so.
   - The margin is 0.02 (`search.CalibrationMargin`). Records are scoped by
     language so a limit can be recorded beside a floor that holds.
9. **`internal/search/live_test.go` is replaced by the live calibration.** The
   old test held every model to one floor over `testdata/notes` in English. The
   calibration corpus is its documented replacement; `make live` runs it for the
   local models, and `IDXR_LIVE_REMOTE=1` for the embedding model of the
   configured API endpoint (only the calibration corpus is sent).
10. **Hardening that the design did not ask for.** The text embedded for a
    question is cut at `MaxQueryRunes` (6000) in `search.embedQuery`, so a long
    conversation cannot send a backend more than it accepts. `llmtest.Server`
    gained `Vectors` so the two-turn fixture can give passages measured
    cosines. Both are test or safety aids, not behavior of the feature.
