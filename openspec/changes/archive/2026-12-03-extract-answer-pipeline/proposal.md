# Proposal

## Why

The retrieval and answer pipeline is written inside the terminal interface.
Query composition, citation processing, the fallback choices, and cancellation
all run in the message loop in `internal/tui/chat.go`, so no part of the
pipeline can be used or tested without a terminal. The next planned capability,
a headless `ask` command, would have to copy it.

## What Changes

- A new package, `internal/ask`, that owns the pipeline: the retrieval query,
  the search, prompt assembly, model streaming, citation processing, and the
  decisions for no passage, no model, a model failure, cancellation, an answer
  that is too long, and an unsupported citation marker.
- A service type with one request (question, previous question, and history)
  and two results: an event stream of retrieved passages and tokens, and a
  final outcome.
- The terminal interface becomes an adapter. It builds the request, forwards
  events into its own channel, and keeps every presentation concern: the
  transcript, the notes and their wording, the citation rail, the source view,
  and the keys.
- The passage locator used in the prompt moves to a method on the index hit, so
  the prompt and the screen share one implementation.
- No behavior change. Wording, notes, layout, and screens stay the same. The
  recorded screens and the interface tests pass without edits.
- **BREAKING**: none. The module is a command, not a library, and no exported
  interface changes.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None. This is a pure refactor. The behavior described by `cited-chat` does not
change, so no specification delta is needed. The change sets
`skip_specs: true`.

## Impact

- `internal/tui/chat.go` loses the pipeline, about 150 lines, and gains an
  adapter.
- New `internal/ask` package with unit tests that need no terminal.
- `internal/index` gains a `Locator` method on the hit type. The screen and the
  prompt both call it, with the screen keeping its own dash for display.
- No new dependency, no configuration change, no index schema change, and no
  behavior change.
