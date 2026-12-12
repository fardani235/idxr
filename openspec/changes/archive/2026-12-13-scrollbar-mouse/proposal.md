# Proposal

## Why

The transcript and the source view now draw a scrollbar, but it is only an
indicator. A person who reaches for it with the mouse finds that nothing
happens: the wheel scrolls, but the thumb cannot be dragged and the track
cannot be clicked.

## What Changes

- A click on the scrollbar track moves a page toward the click.
- A drag of the scrollbar thumb scrolls with the pointer; releasing ends the
  drag.
- A click outside the scrollbar column does nothing.
- The wheel keeps scrolling the page as before.

## Impact

- Affected capability: `cited-chat`.
- Both the transcript and the source view take the mouse.
- No configuration, storage, or command changes.
