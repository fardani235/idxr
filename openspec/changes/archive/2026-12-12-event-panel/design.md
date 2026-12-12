# Design

## What counts as an event

The notes that go through `App.pending` are events: the indexing summary and
its warnings, a settings change, a note about a backend, and the note that no
chat model is configured. They describe a run, not a question.

A note added with `App.notice` is a session disclosure: the conversation is
kept, the answer was not saved, or a new conversation started. It belongs to
the answer or the moment, so it stays in the transcript.

## The log

`App` gains an `eventLog`: a slice of `note`, capped at 100, with an unread
count. `openChat` moves `App.pending` into the log instead of appending a
notice exchange. The log is memory only; it is not written to a file.

## The panel

The panel is docked above the rule and below the transcript. It is hidden by
default. `ctrl+x` toggles it. Its height is a header row plus up to eight
content rows, and it shrinks to the lines it holds and so the transcript keeps
`minTranscriptRows`. While hidden, the hint row shows the unread count before
the usual hints. Opening the panel clears the count.

The panel shows the newest wrapped note lines that fit. If older lines are
left out, the first content row says how many. This is a console tail, not a
scrollable log; the separate screens are the place for browsing.

## What is not changed

- The transcript still holds questions, answers, and session disclosures.
- Paging keys still move the transcript.
- The event log is not persisted, like the recall.

## Risks

A warning can arrive while the panel is hidden. The hint row marks the unread
count with the warning sign, so the person knows to open it.
