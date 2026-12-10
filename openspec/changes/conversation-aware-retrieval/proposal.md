# Proposal

## Why

A follow-up question does not find the passage that answers it. In the terminal
chat, "what is ikagai?" is answered from the IKAGAI page, and "who is the
chairman?" then says the notes do not name one, although the page holds a table
with "Ketua" (the chairman). The table's passage scores 0.4739 against the
follow-up query, just below the fixed relevance floor of 0.5, and the per-file
cap of three passages then drops it.

The floor was calibrated for `nomic-embed-text`; the index in use was built with
`qwen/qwen3-embedding-8b`, whose valid paraphrases score lower. Non-English
questions suffer most: the keyword fallback cannot match them, so a vector
passage lost to the floor leaves nothing. The chat model is not at fault, it
answers precisely in Indonesian, Chinese, and Arabic when the passage reaches
the prompt.

## What Changes

- The relevance floor follows the embedding model that produced the vectors,
  with a setting to override it. A known model carries a calibrated value; an
  unknown one uses a safe default.
- Re-ranking sees the candidates before the per-file and per-section caps; the
  caps apply to the reranked order, so a passage the fused order would cap can
  still become a source.
- A question's retrieval uses the previous two questions, the same two
  exchanges the prompt carries, so a chain of follow-ups keeps its subject.
- An embedding model that documents a query instruction uses it for questions,
  and not for documents.
- The evaluation suite uses the same floor and cap contract as the chat, and its
  baseline is refreshed for the change.
- A regression test reproduces the two-turn dialogue over a fixture, and a
  calibration corpus in English, Indonesian, and Chinese checks that a
  paraphrase reaches the floor and an unrelated question stays below it.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `cited-chat`: the relevance floor, the order of re-ranking and the caps, and
  the follow-up retrieval query.
- `configuration`: a setting for the relevance floor.
- `diagnostics`: the embedding check names the effective floor and its source.

## Impact

- `internal/search` (the floor, the candidate contract, the live floor test),
  `internal/ask` (the pipeline and the no-model path), `internal/llm` (the query
  instruction), `internal/index` (the optional query form of the embedder),
  `internal/config` (the setting), `internal/session` (the effective floor),
  `internal/doctor` (the floor line), `internal/conversation` (the stored
  previous questions), `internal/eval` (the floor, the cap contract, and the
  baseline), `internal/tui` and `cmd/idxr` (the follow-up query and the setting
  surface), and the README.
- The index is unchanged: no re-embedding, no schema change. The stored
  document vectors stay valid; only the query side changes.
- More passages can reach the prompt for a model with a lower floor, so an
  answer can cite a passage it did not before. A question whose best passage is
  below the floor still finds nothing.
