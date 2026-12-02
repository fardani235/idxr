# Design

## Context

See `proposal.md` for motivation. Today the pipeline runs inside the terminal
interaction loop:

- `internal/tui/chat.go:208` builds the history, starts the goroutine, composes
  the retrieval query, searches, builds the prompt, streams the answer, and
  processes the citations.
- The same file decides what to do with no passage, no model, a model failure,
  cancellation, an answer over the size limit, and an unsupported marker.
- The presentation (exchange state, notes and their wording, citation rail,
  source view) lives in the same package.

Constraints: the behavior must not change, the recorded screens must match
without `-update`, no dependency is added, and the index schema and the
configuration are untouched.

## Goals / Non-Goals

**Goals:**

- One code path for answering a question, usable and testable without a
  terminal.
- The same events in the same order as today.
- Unit tests for each outcome without a SQLite index or a terminal.

**Non-Goals:**

- The headless command. It is the next change and will consume this package.
- Any change to wording, notes, layout, keys, or the prompt content.
- A general-purpose chat library, streaming over a network, or tool use.
- Changing history selection: the terminal still decides which exchanges are
  sent.

## Decisions

### Package and API: `internal/ask` with a synchronous callback

```go
type Searcher interface {
	Search(ctx context.Context, question string) (search.Result, error)
}

type Request struct {
	Question string
	Previous string          // the previous question, for the retrieval query
	History  []llm.Exchange  // older exchanges, as the caller selected them
}

type Event struct {
	Kind   EventKind // Retrieved or Token
	Result search.Result
	Token  string
}

type Outcome struct {
	Kind      OutcomeKind
	Err       error
	Text      string          // the raw answer, before citation processing
	Citations llm.Citations   // processed answer, cited numbers, unsupported flag
	Stopped   bool
	TooLong   bool
}

func (s *Service) Answer(ctx context.Context, req Request, emit func(Event)) Outcome
```

The caller owns the goroutine and the event buffer, as the terminal does
today. A channel API was rejected: the service would own a goroutine and
duplicate the coalescing the terminal already does. A range-over-function
iterator was rejected: the outcome is a second value, and cancellation is less
explicit than the context check before each phase.

`Searcher` is an interface so tests use a fake. Depending on `*search.Engine`
would tie the tests to SQLite.

### Outcome kinds, and the mapping that must not change

| Case today | Outcome | Terminal action, unchanged |
|---|---|---|
| Search returns an error | `SearchFailed`, `Err` | Body empty, note "The search failed: ..." |
| Search returns no passage | `NoPassages` | Body empty, no model call |
| Passages but no chat model | `NoModel` | Passage list, note "No chat model is configured..." |
| Stream error, not cancelled, no text | `ModelFailed`, `Err` | Passage list, note "The chat model failed (...)" |
| Stream returns no text | `ModelEmpty` | Passage list, note "The chat model returned no text..." |
| Cancelled, with or without text | `Answered`, `Stopped` | Answer text, note "Stopped..." |
| Answer over the size limit | `Answered`, `TooLong` | Answer text, cut-off note |
| Stream error with some text | `Answered`, `Err` | Answer text, stopped-early note |
| Marker names a source not in the prompt | `Citations.Unsupported` | Note about the unsupported reference |
| Answer cites nothing | `Citations.Cited` empty | All passages listed, info note |

The service emits exactly one `Retrieved` event, then zero or more `Token`
events, then returns. The terminal keeps its generation counter, so an event
from a stopped question is still dropped there.

### Presentation stays in the terminal

The service returns data and kinds, never a sentence for the screen. Notes,
wording, the transcript, the citation rail, the source view, and the keys stay
in `internal/tui`. Moving the wording into the service would make the domain
package depend on presentation and would risk changing the recorded screens,
which are the contract for this refactor.

### History and previous question are both explicit

The two values can differ. The terminal builds history from answered prose and
"the notes do not cover that" exchanges, while the retrieval query uses the
last question of any kind, including one that ended as a passage list. The
request carries both so the retrieval query stays exactly as it is today.

### The locator moves to the index hit

`index.Hit.Locator()` returns `line 14`, `lines 14-38`, or `page 12`, with a
hyphen. The screen keeps its en dash by replacing the hyphen for display, as it
does today; the prompt uses the method directly. Two implementations were
rejected because they drift: one already needed a replacement before use.

### Cancellation

The context is checked before the search, before the stream, and in the token
callback. After cancellation no token is emitted and the stream returns the
context error. The terminal keeps owning the cancel function and the "partial
text stays" rule.

### Decisions made during implementation

These were settled while applying the change, where the design left a choice
open or the code showed a case the design did not name.

- **No `Retrieved` event after a failed search.** The design says the service
  emits exactly one `Retrieved` event. It does, once the search has succeeded.
  A failed search has no result to announce, and the terminal must not take
  the search mode from one, as it does not today. The failure is the
  `SearchFailed` outcome alone.
- **`ask.Interrupted(text, n)` for the terminal's stop.** The terminal settles
  a stopped question at once from the text it already shows and drops the
  service's own outcome by generation, as before. So that the "stopped" case
  is still decided in one place, the terminal asks the service package for
  that outcome instead of building it. `Answer` uses the same function.
- **`Err` is nil when `Stopped` or `TooLong` is set.** The flag is the cause.
  `Err` is set for `SearchFailed`, `ModelFailed`, and an answer that ended
  early for any other reason.
- **Stopped means cancelled, not timed out.** Only `context.Canceled` gives
  `Stopped`, which is today's rule. A deadline that ends the context is the
  failure of the phase it interrupts. The terminal sets no deadline, so
  nothing changes there; a network timeout must not read as a stop.
- **A clean stream end after a cancellation is still `Stopped`.** Tokens that
  arrive after the cancellation are dropped, so the text may be partial even
  when the chat reports no error. The terminal never sees this outcome,
  because it has already dropped the question.
- **The answer size limit is enforced in the service as well.** Both backends
  stop at `llm.MaxAnswerBytes`. The service is written against the `Chat`
  interface, so it applies the same rule to the text it accumulates: a token
  that would pass the limit is dropped, the stream is cancelled, and the
  outcome is `TooLong`. With the real backends the check never fires.
- **`New` instead of an exported struct literal.** The searcher and the chat
  are unexported fields. A nil chat means no model; a nil searcher is a
  `SearchFailed` outcome, not a panic.
- **The terminal settles on the outcome, not on the `Retrieved` event.** For
  no passage and no model, the exchange used to settle in the same step that
  received the search result. It now settles on the outcome, which the service
  returns immediately after. Pressing `esc` between the two gives "Stopped",
  which is what pressing it a moment earlier, during the search, already gave.
  The terminal still switches to the streaming state on `Retrieved` when a
  model will answer; that is display state, and the decision to call the model
  is the service's.
- **`ask` does not import `index`.** The locator is reached through the hit
  embedded in `search.Hit`, so the package imports only `llm` and `search`.
- **New tests in `internal/tui`.** No existing test or recorded screen was
  edited. `outcome_test.go` was added because three note sentences (search
  failed, size limit, stopped early) were reached by no existing terminal
  test; it pins the wording for every row of the outcome table.

## Risks / Trade-offs

- A subtle change in an edge case: the outcome table is tested one case at a
  time, and no recorded screen or terminal test is edited.
- The package turns into a second interface layer: the boundary rule is no
  sentences, no styling, and no terminal types in `internal/ask`.
- Duplicate history logic: history selection stays in one place, the terminal,
  and the service documents that it uses what it is given.
- An import cycle: `ask` imports only `llm`, `search`, and `index`.

## Migration Plan

An internal refactor. No data, configuration, or index migration. A rollback is
a revert of the commits; nothing on disk changes.

## Open Questions

None that change this design. The headless command that will consume the
package is a separate change.
