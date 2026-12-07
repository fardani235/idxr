# Proposal

## Why

Changing the embedding model discards every vector, and the next run sends the
whole corpus to the backend again. Today the run says nothing before it starts:
the first sign is the progress line "embedded 32 of 48,210 passages". On a large
corpus that can take a long time and, with remote embeddings, real money, and
the user cannot plan for either before the requests begin. The index also keeps
no measure of how fast the backend is, so there is no basis for a time estimate.

## What Changes

- Before the first embedding request, a run counts the passages without vectors
  and estimates:
  - tokens, with the conservative estimator already in `internal/llm`;
  - time, from a recorded rate for the same model and backend, when one exists;
  - cost, in US dollars, from an optional price, for the remote backend.
- The estimate is shown on standard error before the first request, carried in
  the `index --json` document, and shown in the TUI while indexing. `--quiet`
  does not hide it: it is a result, not progress. `ask` shows the same line
  when its indexing step must embed.
- The index records passages per second after a successful embedding run, with
  the model and backend. A later estimate uses the rate only when both match.
- Add `search.embedding_price_per_million`, in US dollars per million tokens.
  Zero means the price is not set, and then no cost is shown. It is reachable
  with `--embed-price` and `IDXR_EMBED_PRICE`, shown by `idxr config`, and
  written by `idxr config set`.
- The existing per-batch commit and resume stay as they are. A run that stops
  sends only what is still missing next time, and the estimate covers only
  those passages.
- A model change still discards all vectors. The estimate is taken after the
  discard, so it counts the whole corpus.

Out of scope: a confirmation prompt before a large re-embed, a built-in price
table, currencies other than US dollars, exact provider tokenizers, and any
change to batch size, vector storage, or the meaning of the estimate.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `corpus-indexing`: the embedding step is estimated before it sends, and the
  rate it achieves is recorded for the next estimate.
- `configuration`: `search.embedding_price_per_million` is a setting, with its
  default, flags, environment variable, and validation.
- `headless-commands`: the `index` document and a standard-error result line
  carry the embedding estimate.
- `cited-chat`: the indexing screen shows the estimate before the first
  embedding request.

## Impact

- `internal/index`: the estimate, a `Summary.EmbedPlan` value and a
  `Progress.Plan` pointer, the rate in `meta`, and a store method to read the
  pending texts. `Indexer` gains the configured price and the remote rule.
- `internal/llm`: reuse `Estimate`; no change to its rules.
- `internal/config`, `internal/config/overlay.go`, and `cmd/idxr/config.go`:
  the price setting, flags, environment, show, set, and validation.
- `internal/session`: carry the price into the indexer.
- `cmd/idxr/index.go`, `cmd/idxr/headless.go`, `cmd/idxr/ask.go`,
  `internal/tui`: the line, the document, the progress handling, and the
  indexing view.
- `README.md`: the price setting, the estimate, and the rate.
- No change to the index schema, the stored passages, the vectors, or the
  batching and resume behavior.
