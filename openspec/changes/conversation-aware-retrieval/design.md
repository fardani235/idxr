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
- With the floor at 0.30 the table becomes a vector hit, but its fused score is
  0.0300, behind 153-169 (0.0313) and 128-148, 31-36, and 5-12 above it. The
  cap still keeps the first three. The floor alone is not enough; the caps must
  see the re-ranked order.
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
- A question is embedded in the form its model documents.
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
| `qwen3-embedding`, `qwen/qwen3-embedding` | 0.30 | the initial value; the calibration task settles it |
| anything else | 0.40 | a middle value for an unknown scale |

`search.min_cosine` above zero overrides the table. The **index's recorded
model** is the authority, because its vectors are the ones being scored; the
active configuration model is used only when there is no index. The session
reads `store.Embedding().Model` when it builds the engine. The indexer, not the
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

### The query uses the model's instruction

`qwen3-embedding` documents an instruction for retrieval queries. The embedder
gains an optional query form: an `EmbedQuery` interface in `internal/index`,
next to `Embedder`, checked by type assertion and falling back to `Embed`. The
indexer keeps calling `Embed`; the search path calls `EmbedQuery`. A local model
or an unlisted remote model is unchanged.

Measured, the instruction raised a valid paraphrase from 0.25 to 0.32 and
another from 0.23 to 0.28. The second is still below the 0.30 starting floor, so
the instruction alone does not settle the floor. The calibration measures with
the instruction and chooses between the valid and unrelated distributions; the
0.30 value is a hypothesis, not a promise. If no floor separates them on a model,
that is recorded as a limit.

### Candidates before the cap, cap after the re-rank

`SearchQuery` gains `Result.Candidates`: the fused order, up to
`MaxRerankPassages` (20), without `Cap` or MMR. `Result.Hits` and
`Result.Dropped` keep their current meaning (the capped, MMR-ordered set) for
callers that do not re-rank, including the evaluation suite.

A new `search.Select(ctx, hits, k)` applies `Cap` and then MMR, the current
order, to any list. The ask service then:

1. re-ranks `Candidates` when the setting is on; the call uses only the
   passages the window holds, and is skipped when fewer than two fit;
2. calls `Select` on the re-ranked order, or on the fused order when the call
   is off or falls back;
3. takes the first `TopK` (6) as the sources and builds the prompt.

The no-model path, which returns before the prompt today, calls `Select` and
takes `TopK` before it emits `Retrieved`, so the panel and the JSON never show
twenty uncapped passages.

The alternative, raising `MaxPerFile`, keeps the fused order and lets a long
file fill the prompt. The candidate step gives the decision to the model and
keeps the diversity rule.

The evaluation suite uses the same floor and reads `Candidates` for recall@6
and recall@20, which is what its spec already requires ("the first 20
passages"). Its options stop hardcoding 0.5, its baseline is refreshed after
measurement, and `make eval` runs in the verification.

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
  candidates that fit and is skipped when fewer than two do; the fallback caps
  the fused order.
- **The evaluation baseline moves.** → The change updates the options and
  refreshes the baseline with `make eval-update`; the plan records the new
  values rather than assuming no movement.
- **The two-question query can drift.** → Only two questions, newest first,
  once each; the current question still leads the text.

## Open Questions

- The exact floor for `qwen3-embedding` and the unknown-model default are
  measured by the calibration task and recorded in the table with the corpus
  and date. The initial values above are the starting point.
