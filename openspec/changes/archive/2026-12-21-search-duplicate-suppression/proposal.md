# Proposal

## Why

A workspace often holds the same document in several forms, such as an
original DOCX or EPUB, a Google Docs Markdown copy, and a PDF. Each copy is a
different indexed path, so the current section and file caps do not collapse
them. A search can return several copies of one document as its best results,
and `ask` spends prompt tokens on repeated passages while other relevant
material is left out.

## What Changes

- Search groups indexed files whose normalized content is identical or
  near-identical.
- Each group has one representative file, chosen from the highest-ranked
  candidate in the group with deterministic tie-breaking.
- Candidates from the other files of the group are moved to the dropped set
  before the candidate list, section and file caps, diversity order, and
  optional re-ranking.
- Duplicate grouping works with keyword-only indexes and does not depend on
  stored embeddings.
- Short files and files that share only incidental text are not grouped.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `corpus-indexing`: search suppresses near-identical files before ranking
  caps, diversity, and re-ranking, and reports suppressed candidates in the
  dropped set.

## Impact

- Affects indexing and index schema to store a bounded content sketch for each
  file, plus a non-destructive schema upgrade for existing indexes.
- Affects `internal/search` result selection and `internal/ask` re-ranking
  candidates.
- Affects every consumer of search results: terminal chat, headless commands,
  HTTP API, and MCP server. The existing `hits` and `dropped` document fields
  keep their shape.
