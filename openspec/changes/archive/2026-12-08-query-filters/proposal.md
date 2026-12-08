# Proposal

## Why

A question searches the whole folder. With notes for several projects, a
mailbox, and a set of documents in one corpus, a question about one project
still ranks passages from every other source. The only way to narrow it today
is to change the indexed folder, which is a different index and a different
run.

Users need a way to keep a question inside a part of the corpus, on both the
keyword and the meaning-based path, without editing the configuration.

## What Changes

- **A small filter syntax in the question.** Five fields:
  - `folder:` a path prefix, such as `folder:projects/alpha`;
  - `kind:` `markdown`, `md`, or `pdf`;
  - `heading:` a case-insensitive part of the heading path;
  - `after:` and `before:` a date, `YYYY-MM-DD`.
- A value may be quoted, as in `folder:"My Notes"`. A filter is recognised
  only outside a quoted phrase, so `"folder:notes"` stays a phrase. Repeated
  values of one field are alternatives; different fields are combined.
- **The filter applies before ranking.** Keyword search adds a predicate to
  its query; meaning-based search scans only the matching passages exactly,
  because the approximate index cannot filter. Fusion, diversity, and
  re-ranking then work on the filtered set.
- **An invalid filter is a clear error.** An unknown kind, a date that is not
  `YYYY-MM-DD`, or a question with filters and no words stops before any
  search or model call, and the message names the filter.
- **Dates use the file's modification time**, which the index already has.
  The README says that this is when the file last changed in the folder, not
  the document's own date; a mail file therefore shows its sync time.
- **The filter is not part of the question the model sees.** It is removed
  from the retrieval text and from the prompt. The terminal interface shows
  the active filters, `ask --json` carries them in a `filters` object, and the
  text form writes one line about them.
- No schema change: the path, kind, heading path, and modification time are
  already stored, and the file row is joined by every query that reads a
  passage.

Out of scope: a document date field, a glob or regular-expression filter,
saved or named filters, filters that persist across follow-up questions, and
filtering by language, content, or model.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `corpus-indexing`: a question can be filtered by folder, kind, heading, or
  modification date, and both retrieval paths apply the filter before ranking.
- `vector-search`: a filtered question uses the filtered exact scan whatever
  the corpus size.
- `headless-commands`: the `ask` document carries the filters it applied, and
  an invalid filter is refused before a model call.
- `cited-chat`: the interface shows the filters that are active for a
  question.

## Impact

- `internal/search`: the parser, the filter value, the engine's filtered
  keyword and vector paths, and the result carrying the active filters.
- `internal/index`: the filter predicate on the keyword query and a filtered
  vector scan that reads only matching passages.
- `internal/ask`: parse the question before retrieval, send the clean question
  to the model, strip filters from the history, and carry the filters in the
  event and the outcome.
- `cmd/idxr/ask.go`: parse before the index run, the `filters` document, and
  the text line.
- `internal/tui`: the active-filter line and the layout it needs.
- `README.md`: the syntax, the date meaning, and the exact-scan cost.
- No schema change and no new dependency.
