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
