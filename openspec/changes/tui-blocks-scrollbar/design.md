# Design

## The two blocks

`theme` gains `inputBg` and `questionBg`, a pair of background colours per
terminal background: a grey-blue for the field and a different grey-green for
the question. The textarea's focused and blurred `Base`, `Text`, `CursorLine`,
and `EndOfBuffer` styles carry the field's background, so every row of the
field is filled. `inputView` paints the left indent and the right margin with
the same background, so the block reaches both edges.

The submitted question is built in `exchange.render`: the marker, the title,
the continuation indent, and the padding to the full frame width all carry the
question background. The answer keeps its plain Markdown text, so it is not a
third block.

## The scrollbar

The transcript reserves one column on the right. The frame width becomes
`w-1`, and `withScrollbar` pads each drawn row to that width and appends the
bar. The thumb's size comes from the visible item count and the total item
count; its position combines the top item with the line offset inside that
item, so it moves within a tall answer too. A very uneven transcript gets a
rough bar: it is an indicator, not a ruler.

The source view reserves one column for its body. Its thumb is exact for line
offsets: `offset`, the body height, and the number of lines.

## What is not changed

- The input and the question keep their text and marker colours.
- The answer's Markdown rendering is untouched.
- The terminal's own background and the theme's dark/light choice are
  unchanged.

## Risks

The one reserved column slightly narrows the text and changes the wrapping.
The alternative, an overlay on the last column, would cut the last character of
a full row, which is worse.
