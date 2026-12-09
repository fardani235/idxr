# Proposal

## Why

The chat is still while the model writes and the panel changes state without
showing it: a new answer appears all at once, and a page jump teleports. A
short, controlled motion makes those changes easier to follow, and a setting
lets a person turn it off.

## What Changes

- A `tui.motion` setting with `full`, `subtle`, and `off`; absent means `full`.
  It changes only the screen, nothing stored or sent.
- While an answer is being written, the waiting line shows a small moving text
  indicator, so it works on a terminal without color.
- The marker beside a new answer fades from the accent color to its normal
  color for a moment, without changing the number of lines it takes.
- A page jump in the transcript moves in a few steps; the final position is
  the same as a direct jump.
- The ticker runs only while something moves and stops when it is idle, so a
  still screen costs nothing. Every frame stays within the panel width, and a
  terminal that reports no color loses the fade, not the indicator.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `cited-chat`: the waiting indicator, the marker fade, the animated page
  jump, and the idle rule.
- `configuration`: the `tui.motion` setting, its three values, and its default.

## Impact

- `internal/config`: a `tui` section with `motion`, validated and read as
  `full` when absent; no version change, because a new key with a default does
  not move the file version.
- `internal/tui`: the app update loop and tick, the chat waiting line, the
  marker beside the newest question, the page jump, and the theme.
- Tests for the config value, the frames at each tick, the final frame against
  the still one, the idle case, and a terminal without color.
- The README section on the settings and the keys.
- No new module: the color-profile package is already an indirect dependency
  and becomes a direct one.
