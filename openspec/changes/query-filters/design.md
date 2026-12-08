# Design

## Context

See `proposal.md` for the motivation.

`search.Engine.Search` builds a keyword expression and, when an embedder is
configured, a vector ranking; it fuses them and applies the section and file
caps and the diversity order. `internal/ask` calls the searcher with
`llm.RetrievalQuery(question, previous)`, then builds the prompt and checks the
citations.

The index stores each passage's path, heading path, line or page, and section,
and joins the file row for its kind and modification time. The keyword query
already joins `files`; `hitColumns`/`hitJoins` are shared by the keyword query
and the vector hit loader. The approximate vector index (`vecindex`) offers
`TopK` and no filter.

## Goals / Non-Goals

**Goals:**

- A small, predictable filter syntax that does not break quoted phrases.
- The same filter on both retrieval paths, applied before fusion.
- A clear error for an invalid filter, before any model call.
- The filter visible in the interface and in the JSON document.

**Non-Goals:**

- A document date field, globs, regular expressions, named or saved filters.
- Filters that persist across follow-up questions.
- A schema change or a new dependency.

## Decisions

### Syntax

Five fields, recognised only outside double quotes:

| Filter | Value | Matches |
| --- | --- | --- |
| `folder:` | a path prefix, optionally quoted | the path equal to it or below it, at a `/` boundary |
| `kind:` | `markdown`, `md`, `pdf` | the file kind |
| `heading:` | a part of the heading path, optionally quoted | a case-insensitive substring of the heading path |
| `after:` | `YYYY-MM-DD` | files modified on or after that local date |
| `before:` | `YYYY-MM-DD` | files modified before that local date |

- The field name is case-insensitive and is recognised only at the start of
  the string or after whitespace, so `https://example.com` and a URL path such
  as `https://host/kind:pdf` stay text.
- A value is a bare token or a double-quoted string. A bare value ends at
  whitespace or at one of `,.;:!?)]}"`; a quote begins a phrase and is not
  part of the value. A value that needs a space or one of those characters
  inside it must be quoted. `folder:"My Notes"` is one filter; the quotes are
  not part of the value. There is no escape inside a quoted value. An
  unterminated quoted filter value is a `FilterError` naming the field.
- A filter inside a quoted phrase is text: `"folder:notes"` is a phrase. An
  unbalanced quote in ordinary text is not an error; the final odd segment is
  not a phrase, as in `BuildMatch`.
- `kind:md` is normalized to `markdown`, and the document reports the applied
  value. A trailing `/` in a folder value is ignored.
- Repeated `folder`, `kind`, or `heading` values are alternatives. Repeated
  `after` keeps the maximum date and repeated `before` the minimum; fields are
  combined.
- Unknown fields stay in the text. An unknown kind, a malformed date, an empty
  value, or filters with no words is a `FilterError`. The last one has no
  field: its message asks for a question.

The parser scans the question once, outside quotes, removes the filters, and
leaves every other character as written. `BuildMatch` then sees the clean
text, so a filter value can never become an FTS operator.

Alternative: a separate `--filter` flag. Rejected: a question copied from a
script or a chat would need two inputs, and the interface would have to show
two fields.

### The filter is a value, parsed before search and generation

```go
// in internal/index
type Filter struct {
    Folders  []string
    Kinds    []string
    Headings []string
    After    time.Time // zero: no lower bound
    Before   time.Time // zero: no upper bound
}
func (f Filter) Empty() bool
```

`search.Parse(question) (text string, f index.Filter, err error)` builds it.
`search.Engine` gains `SearchQuery(ctx, Query{Text, Filter})`; `Search` keeps
its signature by parsing first. `internal/ask` parses the current question
before it calls the searcher, passes the clean text to the prompt, and puts
the filter in the query.

`cmd/idxr/ask.go` parses in `runAsk` after the question is cleaned and before
`e.open`, so an invalid filter stops before the index run, which can embed.
The service parses too, for the TUI. The previous question is cleaned
best-effort: if it does not parse, its raw text is used and the current
question still runs. History questions are cleaned the same way before
`BuildPrompt`, so a valid filter typed in an earlier turn never reaches the
model; an invalid one stays as text. The re-ranking call receives the clean
text as well; no model call sees a filter. The transcript keeps the typed
text.

`Result` gains `Filters index.Filter`, so the interface gets the applied
filter from the same result it already reads.

### Keyword search adds a predicate

The store compiles the filter into one `WHERE` fragment with bound parameters:

- folder: `(c.path = ? OR instr(c.path, ?) = 1)`, case-sensitive, with the
  prefix plus `/` in the second argument. `instr` is character-correct for a
  non-ASCII path, and nothing needs escaping. Repeated folders OR the
  predicate; a trailing `/` is already trimmed;
- kind: `f.kind IN (?, ...)`, with `md` already normalized to `markdown`;
- heading: `instr(lower(c.heading_path), lower(?)) > 0` (ASCII case folding);
- after: `f.mtime_ns >= ?`; before: `f.mtime_ns < ?`, both from local
  midnight. A zero bound adds no clause and its time is never converted.

`searchKeyword` takes the fragment and its arguments; `SearchKeyword` and
`SearchKeywordFor` get filtered forms, and the old forms call them with an
empty filter. The full-text match and the filter are combined with `AND`.

### Meaning-based search scans the filtered passages

The approximate index cannot apply a predicate, so when a filter is active the
engine does not use it. It calls:

```go
func (s *Store) ScoreFilteredVectors(ctx context.Context, f Filter,
    query []float32, k int, min float32) ([]vec.Scored, error)
```

which joins `chunks`, `files`, and `vectors`, reads the recorded dimensions,
rejects a query of another size, and keeps only rows with `v.dims = ? AND
length(v.blob) = ?`, so `ScoreBlob` never sees a row of another size. It reads
the matching rows in id order, a page at a time, scores each, and keeps the
best `k`. The query norm comes from `vec.QueryNorm`; ties break by chunk id,
as the exact scan already does. It keeps only a score at or above `min`, and
returns nothing when `vec.QueryNorm` reports no norm, as for an all-zero or
non-finite query. It uses one read query per page, with the same
best-effort snapshot as the disk scan. An empty filter never reaches this
path. This is the exception that `vector-search` records for a filtered
query.

The cost is a scan of every matching vector. A narrow filter is cheap; a broad
one is a full exact scan. The README states it, and the result is correct in
both cases. No notice is added: the search is not degraded, only slower.

Alternative: post-filter the approximate index's candidates. Rejected: it can
return fewer than `Candidates` and misses matching passages the index did not
propose, which is not a filter.

### Date semantics

`after:` and `before:` compare the file's modification time, which the index
already records. For notes this is when the file last changed; for a mail file
it is when the sync wrote it, not the message's `Date` header. The README says
this, and a document-date field is out of scope.

Dates are local calendar dates, built with `time.ParseInLocation` or
`time.Date` and `time.Local`. The bound is the first instant whose local date
is that date; when local midnight does not exist on a daylight-saving
transition, the bound moves to the first valid instant of the day. The test
covers such a zone and saves and restores `time.Local`. `after:2026-01-01`
starts at that instant; `before:2026-02-01` ends just before it. A zero bound
adds no clause. An inverted range, where the latest `after` is later than the
earliest `before`, is a `FilterError` naming the range.

### Errors and the interface

- `search.FilterError` carries the field and a short, escaped value; the
  filters-only case has no field and asks for a question.
- `cmd/idxr/ask.go` parses before `e.open`, so an invalid filter or filters
  alone is a usage error: exit 2, the message names the filter or asks for a
  question, and the JSON document's outcome is `error`. No index run, search,
  or model call happens. The service returns the same error as `SearchFailed`
  for the TUI.
- `ask --json` gains:

```json
"filters": {"folder": ["projects/alpha"], "kind": [], "heading": [],
            "after": "", "before": ""}
```

  The values are the applied ones, and the lists are initialized to `[]` at
  document construction, so an empty value is `[]`, not `null`. `after` and
  `before` are `YYYY-MM-DD`. `question` keeps the text the user typed. The
  text form writes one line on standard error whenever a filter was applied,
  including `no_passages`, `no_model`, and `no_room`, and not hidden by
  `--quiet`, because it is part of the request. With `--json` the same line is
  written to standard error.
- The TUI keeps the applied filter in its own field, copied from
  `Result.Filters` in `onRetrieved`, shows it in a row below the transcript,
  and takes one row from `transcriptHeight`. The line is cleared when a
  question starts, so a refused question does not leave the previous filters.
  The transcript keeps the typed question.

### No schema change

The path, heading path, kind, and modification time are already stored, and
every passage query already joins `files`. The filter adds a predicate, not a
column, so there is no migration and no rebuild.

## Risks / Trade-offs

- **A broad filter makes meaning-based search slow.** It is an exact scan of
  every matching vector. A narrow filter is the intended use; the README says
  so.
- **A local date can begin at an hour other than 00:00.** On a daylight-saving
  transition the bound is the first valid instant of the local date.
- **An inverted date range is refused.** It is more likely a mistake than a
  request for nothing.
- **The date is the file's modification time.** Mail files show sync time, not
  the message's date. Stated, not hidden.
- **Folder prefixes are case-sensitive.** A Linux path is, and the two
  predicate branches share the rule.
- **A bare value ends at whitespace or punctuation.** A value with a space or
  a punctuation mark inside it must be quoted; the README shows the shell
  quoting.
- **The heading match folds case only for ASCII.** `lower()` in SQLite does
  not fold other scripts. The README states that.
- **Filters do not persist across follow-up questions.** A follow-up must
  repeat them; the alternative is hidden conversation state.
- **A filter-only question is refused.** There is no relevance signal to rank
  the matches, so returning an arbitrary set would be misleading.

## Testing

- Parser: every field, quoted values with spaces, a filter inside a phrase,
  an unbalanced quote, an unterminated quoted filter value, a bare value
  followed by punctuation, a trailing `/`, a URL path that contains a field
  name, unknown fields as text, repeated values, `kind:md` becoming
  `markdown`, two date bounds out of order, an inverted range, empty values, a
  malformed date or kind, filters alone, and no filters.
- Dates: a bound on a daylight-saving transition under a non-UTC `TZ`, with
  `time.Local` saved and restored, and a file changed at local 00:30.
- Keyword: the predicate for each field, a non-ASCII folder, repeated folders
  and headings, the combination of fields, and the full-text match.
- Vector: a filtered exact scan for keyword-only, hybrid, no match, a broad
  filter, a mixed-dimension row, a row below `MinCosine`, an all-zero query,
  and ties; an unfiltered question goes through the existing index.
- Ask: parse before search, the clean prompt and rerank text, a previous
  question that does not parse, a filtered history question not reaching the
  model, `FilterError` before a model call, and `Result.Filters`.
- Commands: the `filters` object with `[]` at construction and `YYYY-MM-DD`
  dates, `question` as typed, the text line for
  `no_passages`/`no_model`/`no_room`, with and without `--json`, `--quiet`, an
  invalid filter and a filters-only question with exit 2, `filters.kind` for
  `kind:md`, `TestAskJSON` and its key list, and the README examples.
- TUI: the filter field copied in `onRetrieved`, the row and the reduced
  transcript height, clearing at question start including a refused question,
  and the recorded screens updated with `-update`.
- Documentation: the syntax table, the date meaning, the exact-scan cost, and
  the ASCII case note.
- Verification: `gofmt`, `go vet`, build, `go test ./...`, end-to-end, race,
  and the OpenSpec validation.

## Decisions made during implementation

These were open in the design or came up while building and testing. Each
was decided without asking and is recorded here.

- **Punctuation inside a bare value is refused.** The design ends a bare
  value at `,.;:!?)]}`; the review found that `folder:projects/v1.2` then
  silently filtered on `projects/v1` and searched for `.2`. Punctuation still
  ends a value where the word ends (`folder:notes, what` or a final `.`), and
  a quote still begins a phrase; anywhere else the value is a `FilterError`
  asking for quotes.
- **A date the zone skipped starts the next date.** Samoa had no
  2011-12-30; `after:2011-12-30` starts at the first instant of 2011-12-31,
  the first instant whose local date is not earlier.
- **Section expansion checks ownership.** `Engine.Section` reads the section
  through `Store.SectionTextOf`, which returns nothing unless the section
  still belongs to the passage's file and heading, so a section id reused by
  an index run between the search and the read cannot put another file's
  text, possibly outside the filter, into the prompt.
- **Every trailing slash of a folder is dropped.** The task says one; a
  stored path never ends in `/`, so `folder:projects//` could match nothing
  and would not read back the same from the `filters` line. All are trimmed.
- **A filter takes the whitespace after it.** `the folder:notes floor`
  leaves `the floor`, and the text is trimmed; every other character stays as
  written.
- **Equal bounds are not an inverted range.** The spec refuses an `after`
  that is *later* than the `before`; `after:X before:X` is accepted and
  matches nothing.
- **At most 16 values of one field.** Repeated values are de-duplicated; a
  17th distinct one is a `FilterError`. This bounds the number of bound
  parameters a question can produce. Field names and `kind` values are
  case-insensitive.
- **Midnight is found, not trusted to `time.Date`.** Go returns 23:00 of the
  previous day for a midnight that a daylight-saving change skips (checked
  for `America/Sao_Paulo` on 2018-11-04), so the bound is found by a search
  over the seconds within three hours of it for the first one of the date.
  A repeated midnight gives the first instant of the date as well.
- **A date outside the nanosecond range is clamped.** `UnixNano` is
  undefined outside 1678–2262 and a filter takes any `YYYY` year; the bound is
  clamped to the int64 range, which compares the same against every stored
  modification time.
- **Vector hits are loaded with the filter.** `HitsByIDFiltered` applies the
  predicate when the filtered scan's ids are turned into passages, so an id
  that an index run reused between the scan and the load is not returned
  under a filter it does not meet.
- **The filtered scan reads the recorded dimensions and never opens the
  vector index.** It pages by chunk id with one reader, as the design says;
  the query is validated against the recorded size, and a failure turns
  meaning-based search off for the run, as on the unfiltered path.
- **A filtered query with no word is refused by the engine too.**
  `SearchQuery` returns the filters-only `FilterError`, so a caller that
  builds a `Query` directly cannot run an unranked filtered search.
- **`ask` sets the filter on the result itself.** `Answer` copies the parsed
  filter into the event's `Result.Filters` and into a new `Outcome.Filters`,
  so any `Searcher` reports it.
- **The `Filters:` line is written when the search applied the filter.** It
  comes with the `Retrieved` event, which every outcome after a search has
  (`answered`, `no_passages`, `no_model`, `no_room`, and the model failures).
  A search failure or an interruption before retrieval writes none.
- **The TUI filter row exists only while a filter is active.** The
  transcript gives up its row only then, so the recorded screens without
  filters are unchanged; `filters_80.golden` records the row.
- **A refused question is not a search result in the TUI.** It shows "The
  question was not asked." and the `FilterError` message without "The search
  failed:", and it is left out of the history given to the model, where an
  empty search would otherwise be sent as "The notes do not cover that."
