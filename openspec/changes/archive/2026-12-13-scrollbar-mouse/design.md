# Design

## The hit area

The scrollbar is the last column, `w-1`, of the transcript rows or of the
source body. A click there is read only when the bar has a thumb, so a blank
column does nothing.

## Track and thumb

`scrollbarState` (transcript) and `sourceView.barState` return the thumb's
top row and length. A click inside the thumb starts a drag; a click on the
track above or below it moves a page toward the click, using the same page
jump or scroll as the paging keys. The bar's drawing and the hit test share
the state, so they cannot disagree.

## Dragging

A drag starts on a click on the thumb. Each motion message scrolls by the rows
the pointer moved since the last message, so the page follows the pointer. A
release clears the drag, and leaving the screen clears it too.

## Risk

The transcript's thumb is an estimate, so a drag can move the page by slightly
more or less than the bar suggests. The source view's thumb follows its line
offsets and is exact for line scrolling.
