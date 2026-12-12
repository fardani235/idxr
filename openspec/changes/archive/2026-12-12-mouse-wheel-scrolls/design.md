# Design

## Why the wheel recalled a question

The view is drawn in the alternate screen without a mouse mode. The terminal
then uses its alternate-scroll mode: a wheel turn is sent as Up or Down, and
the question field maps those keys to the recall. The wheel never arrived as a
mouse event, so the tool could not tell it from a key.

## Enabling the mouse

`View.MouseMode` is set to `MouseModeCellMotion`. The terminal then sends a
wheel turn as a mouse message, and the alternate-scroll mode no longer
translates it. This captures clicks as well as the wheel; the terminal's own
text selection needs its bypass key, and the tool's copy keys are unchanged.

## Handling the wheel

`App.Update` handles `tea.MouseWheelMsg` before the screen update. On the chat
screen it calls the same scroll as the paging keys, by `wheelLines` lines. On
the source view it scrolls the source text. It never forwards the message to
the input field, so the recall cannot run.

## What is not changed

- The arrow keys still recall questions while the field is focused.
- The paging keys still move the transcript.
- No click handling is added; a click is ignored.

## Risk

Text selection with the mouse stops working unless the terminal's bypass key
is held. The tool already has copy keys, and the wheel is what the request is
about.
