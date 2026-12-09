# Design

## Context

- The chat input is a single-line `textinput` with a `> ` prompt, a
  placeholder, and a 2000-character limit; long text scrolls sideways inside
  the field. `chatView` draws the rule, the input, the hints, and the status
  line, and sets the field's width to the terminal width minus four.
- In `updateChat`, with the input focused, `up` and `down` scroll the
  transcript one line and `pgup`/`pgdown` page it. With the transcript
  focused, `j`/`k` and the arrows move the selected citation and `[`/`]` step
  answers.
- The transcript window is anchored: an anchor line plus a follow flag, and
  its height is recomputed each frame from the terminal height.
- The question goes to the `ask` service as typed; `search.Parse` reads the
  text, and the tokenizer splits on whitespace.

## Goals / Non-Goals

**Goals:**

- A field that wraps and grows, so a long question is readable and editable.
- A line break inside a question, without making every send need a chord.
- Recall of this run's questions with the arrows, without writing anything.
- A panel that says what is happening and keeps its rows aligned.

**Non-Goals:**

- Motion and animation (backlog item 38).
- Conversations that survive a restart (backlog item 26).
- Changes to the `ask` service, the filters, or any file format.

## Decisions

### The widget

Replace the `textinput` with the `bubbles` `textarea`, already a dependency of
the module: it wraps, moves a cursor across rows, and keeps the editing keys
(`ctrl+w` deletes a word, `ctrl+u` deletes to the start). Its insert-newline
binding is remapped to `alt+enter` and `ctrl+j`; `enter` is handled in
`updateChat` before the widget sees it, so it sends — except while an answer
is being written, where it does nothing, as today. The alternative, wrapping
the single-line widget by hand, means rewriting cursor and editing logic the
textarea already has.

`ctrl+g` stays the workspace key: `updateChat` handles it first, so the
textarea's own select-all binding is never reached. Select-all is not
offered.

### The prompt

The textarea prints its prompt on every row by default; the prompt is drawn
once, on the first row, with the widget's prompt function, so the rows below
the first do not carry a `> ` that would read like a quote. The placeholder and
the character limit stay.

### Growth

Each frame, the field's rows are the wrapped rows of its value at the panel
width, clamped to six: a taller field would crowd a 24-row terminal. Beyond
six rows the field keeps its height and scrolls inside itself, as text areas
do.

### The transcript yields rows

The transcript height subtracts the field's rows. The anchor logic keeps the
**top** anchor when the height shrinks and cuts the window from the bottom, so
a passage at the top of the window stays there; a passage near the bottom may
leave the window, exactly as a narrower terminal behaves today. No new
mechanism is needed. A test scrolls so the passage is at the top and asserts
it stays there while the field grows.

### The recall

The questions are stored in the order they were asked; `Up` walks from the
newest backwards and `Down` forwards again. The ring is capped at one hundred.
An index of -1 means the draft. The first `Up` saves the text being typed, and
walking past the newest restores it. Sending a question appends to the ring and
resets the index. The recall works wherever the cursor is in the field; the
cursor position does not matter. Nothing is written to disk; a restart starts
with an empty recall.

### Key routing

With the field focused: `up` and `down` recall, `pgup` and `pgdown` page the
transcript as today, `enter` sends, `esc` stops an answer, and `ctrl+c`,
`ctrl+s`, `ctrl+r`, `ctrl+g` keep their meanings. With the transcript focused
nothing changes.

### The waiting line and alignment

The hint row under the input, which already carries the key line, shows one
sentence while an answer is being written: the answer is being written, and
`ctrl+c` stops it. The rule between the transcript and the input stays. The
filter line, the field, the hint row, and the status line all indent by the
same two columns and are cut to the terminal width.

### Line breaks in a question

A break is sent as typed. `search.Parse` reads it as ordinary text, the
tokenizer treats it as whitespace, and the prompt shows it as written. A line
break inside a quoted filter value becomes part of the value, which then
matches nothing; the field does not guard this, and the README says a filter
value is one line.

### Decisions taken while building

These were open when the work started and were decided without asking.

- **The waiting line names `ctrl+c`.** `esc` stops an answer only from the
  field; `ctrl+c` stops it whichever part of the chat has the keyboard, so it
  is the key the sentence names: "An answer is being written; ctrl+c stops
  it." A flash from a copy or an export still takes the row until the next
  key, as before: it is the result of something just asked for.
- **Rows of the field below the first hang under the text.** The prompt
  starts at the panel's column; a wrapped row starts two columns further in,
  under the first character of the question, and carries no prompt.
- **A short terminal.** Six rows are the bound, and the field stops earlier
  when the transcript would have fewer than three rows. At ten rows the field
  grows to four.
- **Edited recall.** Text changed after it was recalled is text being typed:
  `up` keeps it as the draft and starts again from the newest question, and
  `down` leaves it alone. A question asked twice in a row is kept once.
  Switching workspace keeps the questions and forgets the place.
- **The field is cleaned as text arrives.** Control characters, direction
  overrides, and invisible tag characters are removed from typed and pasted
  text with `safetext.Display`, so the field never holds a character the
  screen would not draw and the question sent is the question shown. A
  Windows line ending in a terminal paste is one break; a line ending pasted
  with the widget's own `ctrl+v` is two, because the widget inserts that text
  itself, and the README says so.
- **A line break counts towards the limit, and rows are bounded.** The widget
  checks the 2000 characters for text only; the chat refuses a break at the
  limit. The widget draws every row on each key, so the field holds at most
  250 rows, a bound only line breaks reach.
- **Selection is off.** Besides select-all, the widget's shift-arrow
  selection and its copy key are unbound: its copy writes the system
  clipboard itself, past `internal/clipboard`.
- **The row keys.** With the arrows taken by the recall, `ctrl+p` and
  `ctrl+n` move the cursor a row inside the field.
- **The transcript shows the breaks.** A question is drawn on the lines it
  was written with; an exported answer keeps its one-line heading.
- **The first hint.** Indented by two columns it was one column too wide for
  80, so `ctrl+r re-index` reads `ctrl+r reindex` there.
- **A test in a real terminal.** `TestEndToEndQuestionField` drives the
  binary in `tmux`, where `alt+enter` and `ctrl+j` arrive as the terminal
  sends them, and records `cmd/idxr/testdata/e2e_field.txt`.

## Risks / Trade-offs

- **A terminal may send `Alt+Enter` as `Escape` then `Enter`.** → `Ctrl+J` is
  the fallback and both keys are documented.
- **A grown field crowds a short terminal.** → The six-row bound plus the four
  fixed rows leaves fourteen for the transcript on a 24-row terminal.
- **The recorded screens change.** → The goldens are regenerated and the
  harness tests that type into the field are updated with the new keys.
- **The recall holds text already in the transcript.** → Memory only, capped,
  and never written.

## Migration Plan

None: the field and the recall are in-memory state. No file, index, or
document version changes.

## Open Questions

None.
