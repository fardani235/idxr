# Proposal

## Why

The chat input is one line: a long question scrolls sideways, so it is hard to
read and edit. Once a question is sent it is gone, so correcting one means
retyping it. And while an answer is being written, the row under the input
names only the stop key and does not say that an answer is being written.

## What Changes

- The question field wraps at the panel width and grows with the text up to a
  bound, after which it keeps its height and scrolls inside itself. The
  transcript shrinks by the rows the field takes and keeps its place.
- `Enter` sends the question. `Alt+Enter` and `Ctrl+J` insert a line break, so
  a question can be written on several lines.
- While the input is focused, `Up` and `Down` recall the questions of this run,
  newest first, and keep the text being typed. Nothing is written to disk.
  `PageUp` and `PageDown` keep paging the transcript.
- The line under the input says that an answer is being written and names the
  key that stops it.
- The panel rows start at the same column and end inside the terminal width:
  the filter line, the input rows, the hints, and the status line, with one
  rule between the transcript and the input.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `cited-chat`: the question field, its keys, the recall of earlier questions,
  the waiting line, and the alignment of the panel rows.

## Impact

- `internal/tui`: the input model, the chat key routing, the panel drawing, and
  the transcript height.
- The recorded screens in `internal/tui/testdata` and `cmd/idxr/testdata`, and
  the harness tests that type into the field.
- The README section on keys.
- No new dependency: the textarea widget is already part of `bubbles`.
