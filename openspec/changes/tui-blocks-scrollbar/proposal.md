# Proposal

## Why

The question field and the submitted question are both plain rows, and the
transcript has no scroll position: a reader sees only a "↓ more" mark. The
screen does not say where the field ends and the submitted question begins, and
a long answer gives no sense of how far it extends.

## What Changes

- Draw the question field as a full-width block in one background colour.
- Draw the submitted question as a full-width block in a different colour.
- Keep the answer plain, so it does not read as another block.
- Add a scrollbar column to the transcript and the source view: a thumb at the
  window's position, and a blank column when the text fits.

## Impact

- Affected capability: `cited-chat`.
- The transcript and the source body are one column narrower, because the
  scrollbar column is reserved.
- No configuration, storage, or command changes.
- The transcript's thumb is an estimate from the visible items; the source
  view's follows its line offsets.
