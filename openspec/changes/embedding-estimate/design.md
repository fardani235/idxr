# Design

## Context

`Indexer.embed` already does the two things this change builds on:

- when the model or backend differs from the one recorded in the index, it
  deletes every vector and the approximate index in one transaction, then
  records the new model and backend;
- it then loops over `pending(ctx, 32)`, which returns the chunks that have no
  vector, embeds them, and commits each batch. A run that stops leaves the
  committed batches in place, and the next run picks up only the rest.

So resume works today. What is missing is any statement before the requests
begin. `Summary.Embedded` counts what was sent, but only after it happened.
Nothing records how fast the backend is, and the configuration has no price.

## Goals / Non-Goals

**Goals:**

- Count the passages that will be embedded, and estimate tokens, time, and
  cost before the first request.
- Base the time estimate on a rate this machine actually measured.
- Keep the estimate honest when a value is unknown, instead of inventing one.
- Leave batching, resume, and storage unchanged.

**Non-Goals:**

- Asking for confirmation before a large re-embed.
- A built-in price table, or a currency other than US dollars.
- An exact provider tokenizer at estimate time.
- Changing how vectors are stored or compared.

## Decisions

### The price is a setting, and zero means it is not set

`search.embedding_price_per_million` is a `float64`, in US dollars per million
tokens, default 0. It follows the other `search.*` settings: `--embed-price`
and `IDXR_EMBED_PRICE`, a row in `configFlagsHelp`, shown by `idxr config`, and
written by `idxr config set`. `Normalize` rejects a negative, NaN, or infinite
value with the key named.

Zero means "no price is known", not "free". A local backend has no cost
regardless. A remote backend with no price shows tokens and no cost, and the
README says the provider bills per token.

The setting is not part of `settings.Settings` and not part of the index: it
changes no stored row. `Session.Indexer` passes it to the `Indexer` as
`EmbeddingPricePerMillion`.

### One estimate value, computed inside the run

A new value carries the numbers:

```go
type EmbedPlan struct {
    Passages        int
    Tokens          int
    Seconds         float64 // 0: unknown
    CostUSD         float64 // 0: no cost shown
    PricePerMillion float64 // 0 unless the cost applies
    Remote          bool
}
```

`Summary.EmbedPlan` and `Progress.Plan` point to it. It is nil when there is
nothing to embed.

`Remote` comes from the configuration's remote-embeddings rule, carried by
`Session.Indexer` as a second field beside the price. It is not derived from
`Embedder.Backend()`: a local backend returns `"local"`, but a remote one
returns `"remote <host>"`, so an equality test would silently find no remote
backend and never show a cost.

`PricePerMillion` and `CostUSD` are 0 whenever the cost does not apply: a local
backend, or no price set. The configured price is not repeated in a plan where
it does not apply, so a reader of the document cannot compute a cost the
sentence said does not exist.

`Seconds` is the only statement of whether the time is known: 0 means unknown.
There is no separate flag that could disagree with it.

The plan is computed in `embed`, after the model-change discard, and before the
first `pending` call of the loop. Computing it in the command instead was
rejected: the discard happens inside the run, so the command would have to
decide whether a model change is pending and count the passages itself.

### Tokens come from the existing estimator

`internal/llm.Estimate` is already the project's conservative count for a model
without a local tokenizer. The estimate sums it over the pending texts:

```go
func (s *Store) PendingText(ctx context.Context, fn func(string) error) error
```

which streams `chunks` rows with no row in `vectors`, in id order. Streaming
keeps memory bounded, and the context stops the scan. The scan reads the text
once more before it is sent; that is cheaper than the requests it describes,
and it is the price of an estimate that follows this project's own counting
rules instead of a fixed character ratio.

The figure is labelled "about", and the JSON says nothing about exactness: the
value is always an estimate. When no chunk is pending, the count query returns
zero, the scan is skipped, the plan stays nil, and no plan is attached to the
`embed` progress events. Otherwise the scan counts the passages together with
their tokens, and that count is the progress total, so the two agree.

### The time comes from a recorded rate

The index records one JSON value under `meta.embedding_rate`:

```json
{"model":"nomic-embed-text","backend":"local","per_second":9.5}
```

The model and backend are stored with the rate, because a rate belongs to them.
A record is used only when both match the current backend, so a model change
makes the time unknown until the new model has run once.

After the loop ends with `ctx.Err() == nil`, `sum.EmbedError == ""`, and
`sum.Embedded >= 8`, the run records `Embedded / seconds`. The timer starts
immediately after the plan scan returns and before the first `pending`, and
stops immediately after the last successful batch commit. The order is:
discard, compute the plan, start the timer, emit the first `embed` event, then
embed. Starting the timer before the scan would let the scan dilute the rate on
a large corpus; stopping it at the empty-`pending` return would include the
final query. A measured duration of zero or less records nothing.

A run that embedded fewer than 8 passages does not record a rate: startup and
the first request dominate such a run, and the figure would mislead the next
estimate. A run whose backend failed, which sets `sum.EmbedError` and returns a
nil error, records nothing; neither does an interrupted run. A resumed run that
finishes at least 8 passages records the rate it measured, because that is the
backend's pace under the current conditions.

The rate is written through a small function on the store, so a test can make
the write fail and check that the run only warns. A failed write is added to
the summary as a warning; the run itself is still complete.

### The estimate rides the embedding progress events

`embed` attaches the plan to every `embed` progress event it emits, starting
with the first one, whose `Done` is 0. There is no separate phase. A consumer
may receive only the newest event, because the TUI's `waitIndex` drains the
channel to the last message before it returns, and every candidate then carries
the plan.

- `cmdEnv.progressLines` prints the sentence the first time an `embed` event
  carries a plan, before its `Done == 0` check and before its time throttle, so
  the estimate is printed even in a run whose first request starts at once. It
  remembers that it printed, and every other event keeps both guards.
- The sentence is printed even when `--quiet` is set; every other phase is
  dropped when quiet. The function therefore always returns a callback; it no
  longer returns nil for quiet.
- `ask` uses the same callback for its indexing step, so a full re-embed during
  a question is estimated too.
- The TUI renders `idxProgress.Plan`. Because every `embed` event carries the
  plan, the event that survives coalescing still has it, and no separate field
  is needed.
- One sentence builder in `internal/index` turns a plan into text, and the CLI
  and the TUI both call it, so they cannot describe the same run differently.

The text is one sentence:

```
Embedding 1,234 passages: about 456,789 tokens, about 2m 10s, about $0.0091.
```

- Local backend: `no cost` in place of the cost.
- Remote without a price: the cost part is left out.
- No rate: `time unknown`.
- Durations are written in whole units with a space: `40s`, `2m 10s`, `1h 2m`.
- Cost is computed as `tokens * price / 1_000_000`. From one cent it is shown
  with two decimals; below one cent, with four. A nonzero cost below $0.0001 is
  shown as `less than $0.0001`, so a real cost never prints as `$0.00`.

### The JSON document gains one object

```json
"embedding": {
  "passages": 1234,
  "tokens": 456789,
  "seconds": 130,
  "cost_usd": 0.009136,
  "price_per_million": 0.02,
  "remote": true
}
```

`cost_usd` is the product rounded to six decimal places; the sentence rounds
the same value for reading. `seconds` is 0 when unknown. `cost_usd` and
`price_per_million` are 0 whenever no cost is shown: a local backend, or no
price. The key is `null` when nothing is embedded. The document version does
not change: the addition is backward compatible.

### No schema change

The only new stored value is a `meta` key, which the schema already allows.
There is no schema version bump and no migration.

### Decisions made while implementing

These were open in the text above. Each was decided during the work, and is
tested.

- **The price has an upper bound of 1,000,000.** A dollar a token is far above
  any real price. Without a bound, a price near the largest float makes the
  cost infinite, and an infinite number cannot be written in the JSON
  document: the run would end with "the result could not be written". The
  bound is `config.MaxEmbeddingPricePerMillion`, the message names the range,
  and the configuration spec says so. The indexer also treats a price that is
  not a finite number above zero as no price, because its field can be set
  by any caller.
- **A flag or variable writes the price as a plain decimal.** Digits, and an
  optional fraction with digits on both sides of the point: `0.02`, `2`. An
  exponent, a sign, a hexadecimal number, `inf`, and `nan` are refused as "not
  a number of US dollars per million tokens", with the setting and the flag or
  variable named. A minus sign is read, so a negative number is refused by
  `Normalize` with the range named, as `chat.context_tokens` does. An empty
  `--embed-price` is a usage error; `--embed-price 0` unsets the price.
- **The search row** ends `embedding price not set (0)`, or
  `embedding price $0.02 per million tokens`, in the manner of the context
  window on the chat row.
- **`Seconds` is kept to milliseconds and is never 0 when known.** A known
  time shorter than a millisecond is 0.001, so 0 keeps its one meaning. A
  recorded rate that is not a finite number above zero, or that gives more
  than a hundred years, is not a measurement: the time is then unknown. The
  index is a file, and a value in it is not trusted to be what this program
  wrote; the record is also read only up to 4096 bytes.
- **A failure to read the rate leaves the time unknown.** It does not stop
  the run: the estimate is advice.
- **Durations** show the two largest units and drop a second unit of zero:
  `40s`, `2m`, `2m 10s`, `1h`, `1h 2m`, and `3d 4h` from a day up. Seconds are
  rounded to the nearest whole one, minutes and hours likewise in the longer
  forms, and a known time under a second is `1s`.
- **The cost in the sentence** groups thousands (`about $1,234.50`). When a
  cost applies and comes out below $0.0001, including one too small for the
  number type to hold, the sentence says `less than $0.0001`.
- **`cost_usd` is never 0 when a cost applies.** A cost below the six decimal
  places is written as 0.000001, because 0 means that no cost is shown. The
  sentence rule and the document rule both decide "a cost applies" from
  `remote` and `price_per_million`, through `EmbedPlan.Priced`.
- **The pending passages are counted by the rule the batches use.** The text
  above takes the count from `st.Chunks - st.Vectors`. In a damaged index
  that holds vectors without a chunk, that difference is too small or
  negative while passages are still sent, so a run could embed with no
  estimate, or with one that names fewer passages than its tokens are for.
  The run instead counts the chunks without a vector with the query the
  batches are fetched by; zero skips the scan and leaves the plan nil, and
  otherwise the scan counts the passages together with their tokens, and the
  progress total is that number.
- **The token sum stops at the largest integer** instead of wrapping around.
- **The scan has a test seam.** `Store.pendingStep` runs after each text the
  scan reads, so a test can interrupt the estimate between two rows and check
  that no plan is made.
- **A run that stops still carries its estimate.** `Summary.EmbedPlan` is set
  before the first request, so the document of an interrupted run, or of one
  whose backend failed, has the `embedding` object: it is what the run set
  out to send. `null` means the run embedded nothing: search is by keyword, or
  every passage already had an embedding.
- **`ask` writes the line and nothing else.** Its JSON document is unchanged;
  the specification asks only for the line.
- **`progressEvery` is a variable**, so a test can make every progress line
  due and check the order of the estimate and the first "embedded" line.
- **The rate is not removed when the model changes.** It stays on record for
  the old model and backend and is simply not used, so going back to that
  model has a time at once. The next successful run of at least 8 passages
  replaces it.

## Risks / Trade-offs

- **The token count is conservative, not exact.** It is at or above the
  model's own count for prose and can be far below for hexadecimal or base64
  runs, where the model may spend up to three times the estimate. The README
  states that limit.
- **The first run with a model has no time estimate.** That is deliberate; a
  made-up rate would be worse than none.
- **A recorded rate can be stale.** A slow network or a busy provider changes
  it. It is a planning figure, not a promise, and the progress line still shows
  the real pace.
- **The price can be wrong.** The user supplies it, and a provider may count
  retries or tokens differently. The estimate is labelled as such.
- **The scan adds a pass over the pending text.** For a very large corpus it
  takes time before the first request. It is interruptible, and it is small
  next to the embedding requests it describes.

## Testing

- Estimate arithmetic: tokens from texts, cost from tokens and price (remote
  with a price, remote without, local with a price set), seconds from passages
  and rate, each of the three unknowns, and the four cost formats.
- `PendingText`: only chunks without vectors, in order, an interrupted context
  stops it, and nothing pending skips it.
- Rate record: round trip, a corrupt value is ignored, a different model is not
  used, a failed or interrupted run does not replace it, a short run does not
  record, and a failed write through the store's rate-writing seam is a warning.
- Indexer: a model change counts the whole corpus; a resumed run counts the
  rest; nothing to embed gives no plan; every `embed` event carries the plan;
  a remote backend with a price computes the cost, and a local one with the
  same price reports zero.
- Commands: the document keys, the six-decimal cost, the local-with-price case,
  and the null case; the line before the first progress line even when the
  first request starts at once; `--quiet` keeps the line; `ask` prints it;
  `TestIndexJSON` and the README block counts in the process test.
- TUI: the screen renders the plan from the surviving `embed` event through the
  real `waitIndex` coalescing path, and says what is unknown.
- Documentation and verification: `gofmt`, `go vet`, build, `go test ./...`,
  end-to-end, race, and the OpenSpec validation.
