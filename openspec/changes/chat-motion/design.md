# Design

## Context

- The terminal interface has no timer. `App.Update` handles window size, the
  background color, keys, indexing progress, answer streaming, and the screen
  changes; nothing redraws on a clock.
- `theme` holds fixed lipgloss styles for a dark or a light background. The
  background is chosen from `tea.BackgroundColorMsg`. The color profile is
  available from `tea.ColorProfileMsg`, which `Update` does not handle today.
- `transcript.view` renders only the visible items, and each exchange caches
  its rendered lines in `exCache`, so one redraw costs the rows on screen.
- The waiting line is the hint row under the input while `a.asking`, added by
  `chat-panel-input`. The marker beside a question is the `▌` drawn from the
  theme. The newest answer is the last answer exchange, not the last item: a
  notice can follow it.
- Page jumps call `a.scroll(±page)` from `pgup` and `pgdown`.
- `internal/config` has no terminal section. `Chunking *Chunking` is the
  pattern for a file-only setting: absent by default, validated when present,
  and omitted from a save when nil. A new key with a default does not move the
  configuration version.

## Goals / Non-Goals

**Goals:**

- A waiting indicator, a marked newest answer, and a stepped page jump, in the
  chat only.
- One ticker, only while something moves.
- Three levels, with `off` for a reader who does not want motion.
- Text motion that works without color, and no frame outside the panel.

**Non-Goals:**

- Motion on the setup, indexing, or source screens.
- Dimming the answer text: it is rendered by glamour and chroma with their own
  colors, and a second rendering path for a short effect is not worth it.
- Mouse support, persistent conversations, or any change to `ask`.
- A per-element setting; the three levels are the whole choice.

## Decisions

### One ticker with a generation counter

The app gains a `motion` state: a generation number, the current frame, and
what is animating. Starting an animation increments the generation and
schedules `tea.Tick(frameTime, func(time.Time) tea.Msg { return motionTickMsg{gen, frame} })`.
A tick whose generation is stale is ignored. A live tick advances the frame and
schedules the next one while anything is still moving; the last tick clears the
state and returns no command. An idle screen therefore has no timer.

The state stops, and the generation moves on, when the animation finishes,
when the answer ends or is stopped, when a new question starts, when any
screen changes (the source view, setup, indexing, workspaces, quit), and when
the motion level changes. Those are the cases that would otherwise leave the
indicator running or draw a frame on another screen.

### The frame time

Eighty milliseconds, about twelve frames a second, is short enough to look
smooth in a terminal and long enough that a redraw of one screen is cheap. The
waiting indicator runs for as long as the answer takes, because it is the
motion; the marker fade is four frames, and the page jump is three.

### The three levels

- `full`: the waiting indicator, the marker fade, and the stepped jump.
- `subtle`: the waiting indicator only.
- `off`: nothing moves; the waiting sentence is still shown.

The default is `full`. The setting is a `tui.motion` key, read from the file
only, like `chunking`: there is no flag and no environment variable.

### The waiting indicator

The sentence stays, and a small text indicator is placed at its start: `· `,
`·· `, `··· `, then back. The start, not the end: the row is cut with `fit`,
and at 40 columns a trailing indicator would be cut off first. The row is one
row and never wider than the terminal.

### The marker fade

The marker beside the newest question is the `▌` drawn from the theme. With
`full` it is drawn in the accent color on the first frame and returns to its
normal color over four frames. Only that one styled character changes color,
so the answer's own rendering is untouched, the wrapping cannot change, and the
number of lines is the same in every frame. When the renderer reports no
color, the marker is normal at once.

The fade starts only when the marker's line is inside the window. A tall
answer that follows the bottom has its question above the window, so the fade
would draw nothing while the ticker still woke the program; there the marker
is normal and no frame is scheduled. If the reader scrolls the marker out of
the window during the fade, the next frame ends it.

It does not start for a `NoRoom` outcome either: that exchange is a warning
that no passage fits the model's window, not an answer.

Dimming the whole exchange was rejected: the answer is glamour and chroma
output with its own SGR sequences, so an outer color would be overridden by
every inner sequence and a reset would end it. Rendering the answer again
through a second style for a short effect is more work than the signal is
worth.

### The page jump

A page jump with `full` moves in three steps: the app stores the remaining
lines and each tick scrolls a third, with the last step exact. A new jump
restarts the count. With `subtle` or `off` the jump is direct. The transcript's
anchor handles each step as an ordinary scroll, and the selected exchange is
not changed by scrolling. A jump the window cannot take — up at the top, down
while following the bottom — moves directly and schedules nothing.

### Color and the test seam

`Update` gains a `tea.ColorProfileMsg` case: a profile of `Ascii` or `NoTTY`
means no color, and the marker fade is skipped. Comparing the profile imports
`github.com/charmbracelet/colorprofile`, already an indirect dependency; it
becomes a direct requirement.

The harness runs commands against a real clock, and its quiet period is
shorter than one frame, so a test could read a mid-fade screen. `Env` gains a
seam that turns the real ticker off; tests then send `motionTickMsg` by hand
and compare frames without waiting. The ordinary `ask` helper drains the
motion after the answer, so a screen read after it is the settled one; a test
that watches the frames uses `askWatching`, which stops at the end of the
answer and leaves the fade running.

### The setting in the file and the config command

`Config` gains `TUI *TUI` with `Motion string`. `Normalize` accepts an empty
value, `full`, `subtle`, and `off`, and refuses anything else; it does not fill
a default, so a file without the section stays without it and `Save` does not
add it. The TUI resolves an empty value to `full` when it reads the setting.
`idxr config` prints the effective level in its text form, and the JSON shows
the `tui` section only when the file holds it.

### Tests

The animation is driven by messages, so tests send `motionTickMsg` directly
instead of waiting on a clock. A test draws the same state at each frame and
asserts the last frame equals the still frame, the line count never changes,
and `Update` returns no command when idle. The existing tests that compare the
waiting line with an exact string are relaxed to a prefix and an indicator
assertion. The goldens capture finished screens, so the fade itself is not
recorded; `answer_80.golden` stores raw escape sequences, so the marker's new
resting colour moves that one file by a byte, as the decision below records.

### Decisions taken while building

- **The marker has a colour of its own.** It was drawn in the accent colour,
  so a fade "to its normal colour" had nowhere to go. The resting marker is
  now a muted blue (256-colour 67 on a dark background, 60 on a light one),
  and the fade runs accent, two steps, marker. The one raw golden that holds
  the marker's escape sequence, `answer_80.golden`, changes in that byte only.
- **The indicator frames are padded.** `·   `, `··  `, `··· ` are each four
  columns, so the sentence after them does not shift on every frame.
- **A shorter sentence on a narrow row.** At 40 columns the indicator and the
  whole sentence do not fit, and `fit` cut `ctrl+c` off. When the row cannot
  hold both, the sentence is `Answering; ctrl+c stops it.`, so the indicator
  and the key that stops both stay.
- **What "an answer is added" means.** The fade starts when an answer is
  concluded by its stream: answered, passages, nothing found, refused. An
  answer the user stopped with `ctrl+c` or `esc` gets no fade: the screen goes
  still at once, as the scenario for a stopped answer asks.
- **The answer's end restarts the ticker.** When the waiting indicator stops
  the generation moves on even if the fade starts in the same update, so the
  indicator's tick in flight is stale and the fade has a ticker of its own.
- **One sync point.** `Update` wraps the old handler and then brings the
  motion in step: outside the chat it stops; the indicator follows
  `a.asking`; the ticker starts when something moves and is made stale when
  nothing does. Screen changes are covered by this rule, not by a call in
  each opener, so a new screen cannot forget it. Quitting from the chat stops
  the motion explicitly as well.
- **A jump under way is finished, not dropped.** A new jump, a new question,
  or a screen change moves the rest of the current jump at once, so a series
  of jumps ends where the same direct jumps would. Adding the two jumps into
  one would differ at the top of the transcript, where a direct jump clamps.
- **A reveal finishes the jump.** Found in review: `pgup` and then `tab`,
  `[`, `]`, `j`, or `k` within the jump let the remaining steps scroll the
  revealed answer away again. `App.reveal` now finishes a jump under way
  before it moves the window; `TestPageJumpThenReveal` holds it.
- **`motion` is written even when empty.** `Save` merges a section key by
  key, so an omitted empty value would have kept an old `subtle` in the file.
  The key has no `omitempty`; an absent section is still dropped.
- **Each step waits for its tick.** A jump moves nothing on the key press;
  three ticks move a third each, the last exact (240 ms in all).
- **The test seam is a function.** `Env.Tick` replaces `tea.Tick`; the test
  world counts the frames asked for and returns no command. One program-level
  test runs the real ticker and sees every indicator frame on screen.
- **The `config` row.** The text form gains `tui  motion <level>`, with
  `(default)` when the file sets none, after the `mail` row. The README's
  example and its test follow it.
- **A refused value is quoted and shortened.** The `tui.motion` problem is
  built with `strconv.Quote` of at most 40 characters, as `search.rerank`'s
  is, so a control character or a long value in the file cannot reach the
  terminal as it is.
- **A value that was never normalized reads as `off`.** `Config.Motion`
  returns `off` for an unknown value, so a configuration built in memory
  without `Normalize` cannot turn motion on.

## Risks / Trade-offs

- **A redraw every 80 ms while an answer streams.** → Only the visible rows are
  rendered, and the ticker stops when the answer ends.
- **Motion can distract or make a reader unwell.** → `off` removes it, and the
  setting is documented in the README.
- **A stale tick can draw after a screen change.** → The generation counter
  makes it a no-op, and the screen change resets the state.
- **The marker fade is one character.** → It is the signal the terminal can
  carry without re-rendering the answer; the waiting indicator and the page
  jump carry the rest.
- **The color profile arrives as a message.** → Until it does, the app assumes
  color; the first frame with the profile corrects it.

## Migration Plan

None. A new key with a default; an older file reads as `full`, and no file is
rewritten unless something else saves it.
