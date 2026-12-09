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
not changed by scrolling.

### Color and the test seam

`Update` gains a `tea.ColorProfileMsg` case: a profile of `Ascii` or `NoTTY`
means no color, and the marker fade is skipped. Comparing the profile imports
`github.com/charmbracelet/colorprofile`, already an indirect dependency; it
becomes a direct requirement.

The harness runs commands against a real clock, and its quiet period is
shorter than one frame, so a test could read a mid-fade screen. `Env` gains a
seam that turns the real ticker off; tests then send `motionTickMsg` by hand
and compare frames without waiting.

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
assertion. The goldens are ANSI-stripped and capture finished screens, so the
marker fade does not move them; the fade ends in the normal color.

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
