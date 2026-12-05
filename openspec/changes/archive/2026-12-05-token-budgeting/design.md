# Design

## Context

See `proposal.md` for the motivation.

Today:

- `llm.BuildMessages` puts the system rules, the last two exchanges (answers
  clipped to 1200 characters), and the numbered sources into the prompt. The
  sources are the `TopK` hits (six by default); nothing counts the result.
- The local chat request fixes `num_ctx` at 8192 and sets no `num_predict`; the
  remote request sets no `max_tokens`.
- `llm.Chat` exposes the model name and origin only. `ModelInfo` has the size
  and the capabilities, not the context length.
- `ask.Answer` numbers all hits (`n = len(res.Hits)`), streams the answer,
  checks the citations against `n`, and emits the full result before the
  answer. The TUI and the `ask` document use the full hit list.
- `config.Chat` has the backend, the local model, and the remote model. There
  is no context setting.

## Goals / Non-Goals

**Goals:**

- A prompt fits the model's context window, including the answer reserve.
- The window comes from the model where it can, with an explicit override and
  a fixed fallback.
- The remote request has a predictable answer limit.
- The chat and the `ask` document show the cost.
- The citations name only the passages in the prompt.

**Non-Goals:**

- An exact tokenizer for every model family. The layer allows one; the first
  implementation is the conservative estimate.
- A per-question budget setting. The context window is the only setting.
- The embedding tokens, the index cost, or a prompt cache.
- A change to retrieval, the fusion, or the source order.
- Truncating a passage. A passage that does not fit is dropped.

## Decisions

### The token layer

A new `internal/llm/tokens.go` (the package stays `llm`) holds:

```go
type Counter interface {
    Count(text string) int
    Exact() bool
}

func Estimate(text string) int
```

- `Estimate` is the implementation for every model in this build. It counts
  a letter or a space as one third of a token, a digit or an ASCII punctuation
  mark as one token, and every other rune as one and a half, rounds up, and
  adds one. Latin prose is overcounted by about a third against a
  4-bytes-per-token tokenizer; tables of numbers and JSON are covered by the
  full token per digit and punctuation mark; CJK and emoji are overcounted
  enough that the estimate is not below the model's count on the test texts.
- The counts are estimates, and the places that show them say so. A later
  change can add an exact counter behind the same interface; nothing in the
  budget depends on the count being exact, only on it being an upper bound.
- The test table holds short texts in English, Indonesian, CJK, emoji, and
  mixed text, with the counts measured from the target tokenizers. The
  estimate must be at least each count.

Alternative: a real BPE tokenizer. Rejected for now: the tables are large, the
models differ, and a conservative estimate is enough to fit the window.

### The context window

`llm.Context` resolves the window for a chat model:

```go
type ContextSource string // "setting", "local service", "known model", "fallback"

func Context(ctx context.Context, chat Chat, configured int) (tokens int, source ContextSource)
```

The order is:

1. `chat.context_tokens` when it is positive. An explicit number wins.
2. The local service's `/api/show` for the model, when the service reports a
   `model_info` key ending in `.context_length`.
3. A small table of known remote model prefixes and their windows.
4. 8192.

The local lookup is cached for the run and is tried once. A failure or a
missing key falls through to the table or the fallback. The doctor shows the
window and the source. `chat.Chat` gains a way to carry the resolved window
and the reserve:

```go
type Chat interface {
    Model() string
    Origin() string
    Budget() Budget
    Stream(ctx context.Context, messages []Message, onToken func(string)) error
}

type Budget struct {
    Context int // the model's window
    Answer  int // the reserve
}
```

The `Session` resolves the context with the configured value and constructs
the chat with the `Budget`. The `Budget` is the same one the request options
and the prompt builder use.

The known table covers the common API models by prefix and is deliberately
small. An unknown model uses the fallback until the user sets the number. The
table is a convenience, not a contract; the setting is the reliable path.

### The answer reserve

`answerReserve(context)` is `clamp(context/4, 512, 4096)`: a quarter of the
window, never below 512 tokens and never above 4096. It is the `num_predict`
of the local request and the `max_tokens` of the remote request, and the
prompt budget subtracts it before admitting the history and the sources.

The local `num_ctx` is the context window, not 8192. A local model whose
window the service reports smaller than 8192 gets its real window.

### The prompt budget

`llm.BuildPrompt(history, hits, question, budget)` returns:

```go
type Prompt struct {
    Messages []Message
    Sources  []Source // the ones in the prompt, numbered 1..n
    Cost     Cost     // estimated prompt tokens, sections, used/dropped
}
```

The fit, in order:

1. The system rules and the question are counted first. They are never
   dropped.
2. The reserve is subtracted from the window.
3. The remaining budget is shared: the history may use at most a quarter, the
   sources take the rest. The two shares are constants, not settings.
4. The history is admitted newest first, within its share; an exchange that
   does not fit is dropped with every older one.
5. The sources are admitted in rank order, within the source share. The first
   source that does not fit ends the list; the lower-ranked sources are
   dropped. A passage is not cut to fit.
6. If not one source fits, `BuildPrompt` returns no sources and the ask ends
   without a model call.

The prompt's cost holds the estimated tokens for the system rules, the
question, the history, the sources, the prompt total, the window, the reserve,
and the counts used and dropped. The estimate for the whole prompt is the sum
of the parts plus a small fixed margin, so it cannot be lower than a recount.

### The prompt set is the citation set

`ask.Answer` uses the prompt's sources for numbering and for the citation
check (`n = len(prompt.Sources)`), and the `Retrieved` event carries those
hits, not the full result. The TUI's fallback that shows every source shows
the prompt set; the dropped passages are not in the rail. The `ask` document's
citations and the text form use the prompt set. The dropped count is shown in
the cost line and the document.

This keeps the existing rule "every citation refers to a chunk in the prompt"
true after trimming. A marker that would name a dropped passage is treated as
invented, because the number was never in the prompt.

### The request options

- Local: `"num_ctx"` is the window and `"num_predict"` is the reserve, both in
  the existing `options` object.
- Remote: `"max_tokens"` is the reserve, beside `temperature`.

### The cost in the interface

- The TUI: an answer note reads `Prompt: about 1,234 of 8,192 tokens; answer
  reserve 2,048; sources 4 of 6.` It appears after the answer, like the other
  notes, and does not replace the rail or the text.
- The `ask` command: the text form prints the same line on standard error, and
  the JSON document carries `prompt_tokens`, `context_tokens`,
  `answer_tokens`, `sources_used`, and `sources_dropped`.
- The doctor: the chat model check names the window and its source.
- The setup screen: the chat model line shows the effective window when it is
  cheap to do so; the doctor remains the authority.

### The configuration

`config.Chat` gains `ContextTokens int` (`json:"context_tokens"`, 0 means
automatic). It follows the existing setting path: the file, `--context-tokens`,
`IDXR_CONTEXT_TOKENS`, `idxr config` (shown as automatic or a number),
`idxr config set`, and validation (a whole number from 0 up, with a generous
upper bound of 1,000,000 to catch a misplaced value). The file version does
not change: a file without the key reads 0, and the next write records it.

### The no-room outcome

`ask.OutcomeKind` gains `NoRoom`, set when the fixed parts and the reserve
leave no room for one passage. The model is not called. The TUI note says the
model's context is too small for the prompt and that no answer was written.
The `ask` command exits 3 (the same status as no passage) and its document
carries `outcome: "no_room"`; a reader can tell the two apart by the outcome.

## Risks / Trade-offs

- **The estimate is not exact.** A rare script may cost more per rune. The
  margin and the test table bound it; the cost shown is named as an estimate.
- **The local service may not report a window.** The table or the fallback is
  used; the doctor names it. A user with an unusual model sets the number.
- **The remote table goes stale.** New models fall to the fallback until the
  setting is used. The table is small and checked in tests.
- **A small window holds few sources.** The lowest are dropped; the answer
  says how many were used. A window that holds no source ends as `NoRoom`.
- **The answer reserve can cut a long answer.** The reserve is a quarter of
  the window. The existing stop/size notes still apply.
- **The request option is not universal.** An OpenAI-compatible endpoint that
  rejects `max_tokens` fails as it would for any other unsupported field; the
  user can change the model or endpoint.
- **The citations change.** A dropped passage is not shown as a source, even
  though the search found it. The cost line says how many were dropped.

## Open Questions

None that change the specs or the approach. The estimate constants, the
reserve clamp, the history share, and the known table are fixed in this design
and covered by tests; a later change can refine them with measurements.

## Implementation Notes

Decisions made while applying the change, where the design left a choice or
the code showed something the design did not expect. None changes a spec.

### Decisions

- **The local lookup is made at the first question, not when the session
  opens.** The design has the session resolve the window. Building the model
  clients contacts nothing today, and the terminal builds them on its
  interface goroutine, so a request there could hold the screen. The chat
  carries the setting and resolves the window the first time a prompt is
  built, on the goroutine that answers. `Chat.Budget()` is as designed.
- **The lookup is bounded and is one request.** It is given up after five
  seconds, is not retried, and reads at most 8 MiB. A lookup that the caller
  cancelled is not kept, so stopping a question does not fix the fallback for
  the run; a lookup that failed or timed out is kept, as designed.
- **A local model is not looked up in the table.** The table names API
  models. A local model the service says nothing about gets the fallback,
  also when its name starts like an API model's.
- **What the service reports is checked.** A window is a whole number above
  zero in plain digits. A number above 1,000,000, the bound of the setting,
  is taken as 1,000,000. When several keys end in `.context_length`, the key
  of `general.architecture` is used, and otherwise the smallest value.
- **The prompt's sources are the top of the ranking, not a selection from
  it.** The first passage that does not fit ends the set, and every
  lower-ranked passage is dropped with it. The cited-chat delta and the
  no-room scenario say so, and the backlog's "drop the lowest-ranked"
  agrees. Skipping a passage that does not fit to admit a lower one was
  rejected: the prompt set would then no longer be the top of the ranking,
  which is the order the citations follow.
- **The estimate spends a full token on digits and ASCII punctuation.** The
  measurement showed that a third of a token for those characters left CSV,
  JSON, symbol runs, and tables undercounted by up to three times. Counting
  them whole covers those texts. What remains undercounted is a long run of
  hexadecimal letters or base64, which is named in the README and pinned in
  `TestEstimateKnownLimits`.
- **The doctor gives the context lookup the same bound as a question.** It
  used the three-second probe bound, so a service that answered in three to
  five seconds made the doctor report the fallback while a question would
  have used the reported window.
- **A nil chat gets the fallback budget.** `BudgetFor` panicked on one, while
  `Context` treated it as unknown and returned the fallback; both now agree.
- **The history gives way to the best source.** Task 3.1 says the lowest
  source is dropped and then the oldest exchange; the spec scenario says the
  oldest exchange is dropped before any passage. Both hold as follows: the
  history is admitted within its quarter, the sources take what is left, and
  when not even the best source fits, the oldest exchanges are dropped until
  it does. A previous answer never ends a question as `NoRoom`.
- **A larger window can hold fewer sources.** The history is admitted before
  the sources, so a window that has room for one more exchange gives the
  sources that much less. The sources always have three quarters of the room.
- **The `Retrieved` event carries the prompt set, the dropped passages, and
  the cost,** and is emitted after the prompt is fitted. Without a chat model
  no prompt is built and it carries every passage, as before. The outcome
  carries the cost as well.
- **`NoRoom` in the terminal is its own kind of exchange.** It is not shown
  as "nothing relevant was found" and it does not enter the next prompt's
  history as "the notes do not cover that"; both would be false.
- **The cost line of `ask` is progress.** It goes to standard error next to
  the "asking" line and is silenced by `--quiet`. The JSON keys are always
  written.
- **The counts per message.** Four tokens are added for every message, for
  the role and the separators of a chat template, and the fixed margin is 16.
- **The table** holds `gpt-4o`, `gpt-4.1`, `gpt-4-turbo`, `gpt-4`,
  `gpt-3.5-turbo`, and `claude-`. `gpt-4.1` is listed at the bound of
  1,000,000. Models that reject `max_tokens` or a temperature of 0 are left
  out: they fail for that reason whatever their window.
- **The setup screen does not show the window.** It is not cheap there: for
  a local model it takes a request to the service. The doctor shows it.
- **`idxr config` shows the window for every backend,** also `none`, so the
  value a later switch of backend would run with is visible.
- **`chat.context_tokens` and the secret-field test.** The test that no
  configuration field can hold a secret matches the word "token". The field
  is exempt by its exact name, and the test checks that it is a number.

- **The source wrapper guard was corrected.** `guardSource` looked for the
  wrapper's tags in a lowered copy of the passage and used the offsets on the
  passage itself. A character that changes length when lowered, such as the
  Kelvin sign, made it fail with a slice out of range, which ended the
  program, or made it miss a closing tag, so a note could end its own source
  and start another numbered one. The fault is older than this change, but
  the prompt builder passes every passage through the guard, so it is fixed
  here: the tags are matched on the passage's own bytes. An independent
  review of the change found it.
- **The table has entries for older, smaller models** of a listed family
  (`gpt-3.5-turbo-0613`, `gpt-3.5-turbo-instruct`, `claude-2`,
  `claude-instant`), so a prompt is not sized above what a listed name holds.

### Left as designed

- **A lookup that failed is kept for the run.** A local service that is still
  starting at the first question leaves the session at the fallback of 8192
  until the next start, while `idxr doctor` asks again and may show the real
  window. Keeping only a definite answer would mend it at the cost of a
  repeated wait on a service that does not answer.
- **A question stopped while the window is learned emits no `Retrieved`
  event,** so the notice of a degraded search is not shown for it.

### Measurements

Measured on 2026-12-05 with Ollama 0.34.4 and the tokenizers of `qwen3:0.6b`
and `qwen2.5-coder:3b`, which agreed on every text. The tokenizers of the API
models were not measured.

- **The estimate holds on the test texts.** It is at or above the model's
  count for English, Indonesian, French, Chinese, Japanese, Korean, Russian,
  Arabic, Thai, Hindi, emoji, and mixed text. The table is in
  `internal/llm/tokens_test.go`.
- **The estimate is not an upper bound on every text.** A model spends close
  to one token on each character of a hexadecimal number or a base64 run, but
  the letters in such a run are letters to the estimate and cost a third of a
  token each. A long run of that kind can cost up to three times the estimate
  for its letters. The rest is covered: digits and ASCII punctuation cost one
  token each. Examples, as estimate against model: a CSV of numbers 58 against
  60, two UUIDs 62 against 67, a line of dates and numbers 62 against 65. A
  symbol run counts 35 against 19, a JSON object 53 against 39, and a Markdown
  table 63 against 37. The worst case is a factor of three, and it needs a
  passage made mostly of hexadecimal letters or base64. The remaining texts
  are pinned in `TestEstimateKnownLimits`, and the README names the limit.
- **The model's whole window costs memory on the local service.**
  `qwen3:0.6b` loads at 1.5 GB with `num_ctx` 8192 and at 5.5 GB with its
  reported window of 40,960. The specs require `num_ctx` to be the window, so
  this is as specified; `chat.context_tokens` is the way to hold it down, and
  the README says so under Limits.

