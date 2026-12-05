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
  ASCII runes as one token per three and every other rune as one and a half,
  rounds up, and adds one. Latin text is overcounted by about a third against
  a 4-bytes-per-token tokenizer; CJK and emoji are overcounted enough that the
  estimate is not below the model's count on the test texts.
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
