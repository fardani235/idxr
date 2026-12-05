# Proposal

## Why

The prompt is sized in characters, the local request fixes the context at 8192
tokens, and nothing checks the sum against the model's window. A long history,
six long passages, or a model with a smaller window can overflow the context;
a model with a much larger window leaves room unused, and a remote request has
no answer limit, so its cost is not predictable. The tool also does not show
how much of the window a question used.

## What Changes

- Count tokens through one layer: an exact counter for a model with a local
  tokenizer, and a conservative estimate for the models that have none. The
  displayed counts are named as estimates where they are.
- Learn the chat model's context window from `chat.context_tokens` when it is
  set, otherwise from the local service, then a table of known remote models,
  and otherwise a fixed fallback. The doctor reports the window and where it
  came from.
- Build the prompt to a budget: reserve part of the window for the answer,
  count the system rules and the question first, then admit the previous
  exchanges and the highest-ranked passages. Drop the lowest-ranked passages,
  and then the oldest exchange, until the prompt fits. Call the model only when
  at least one passage fits.
- Make the prompt set the citation set: a passage dropped from the prompt is
  not numbered, not cited, and not shown as a source. The search result carries
  the passages used and the passages dropped.
- Ask the backend to stop the answer at the reserved size: `num_predict` for
  the local service and `max_tokens` for the API endpoint. The local `num_ctx`
  is the model's window, not a fixed 8192.
- Show the estimated prompt tokens, the context window, the answer reserve, and
  the passages used and dropped, in the chat answer and in the `ask` document.
- No new dependency for a tokenizer, no index schema change, and no change to
  retrieval itself. The context setting is the only new setting.

## Capabilities

### New Capabilities

- `token-budget`: how a model's context window is learned, how the prompt is
  counted and allocated within it, which parts are dropped first, how the
  answer reserve is requested, and what is reported about the cost.

### Modified Capabilities

- `cited-chat`: the prompt holds the passages that fit the token budget, the
  citations refer to that prompt set, and the answer shows its prompt cost.
- `headless-commands`: the `ask` document carries the prompt cost.
- `configuration`: `chat.context_tokens` is a setting, reachable through the
  flag and the environment variable, shown by `idxr config`, and written by
  `idxr config set`.
- `diagnostics`: the chat model check reports the context window and its
  source.

## Impact

- `internal/llm`: a token counter layer and an estimator, the model context
  lookup, the budgeted prompt builder, and the request options.
- `internal/ask`: the budget, the prompt set and its citations, the new outcome
  when no passage fits, and the counts in the outcome.
- `internal/session`: the context setting reaches the chat and the budget.
- `internal/config`: the new setting, its flag, variable, validation, and
  display.
- `cmd/idxr`: the `ask` document and the text form.
- `internal/tui`: the prompt cost in an answer.
- `internal/doctor`: the context window and its source.
- README, and tests for the counter, the context lookup, the budget, the
  citations, and the request options.
