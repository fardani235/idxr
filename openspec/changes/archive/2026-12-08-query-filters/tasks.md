# Tasks

## 1. The filter and the parser

- [x] 1.1 Add `index.Filter` with folders, kinds, headings, and the two date bounds. Add `search.Parse(question) (text string, f index.Filter, err error)` that recognises the fields at the start of the string or after whitespace, reads a bare value up to whitespace or `,.;:!?)]}"`, reads a quoted value without escapes, removes the filters, and leaves the rest as written. Normalise `md` to `markdown`, trim one trailing `/` from a folder, keep the maximum `after` and minimum `before`, and treat an unbalanced quote in ordinary text as text. Test every rule, a URL path containing a field name, repeated folders and headings, two out-of-order date bounds, a trailing slash, and an unterminated quoted filter value.
- [x] 1.2 Add `search.FilterError` with the field and an escaped value; give the filters-only case no field and a message that asks for a question. Refuse an inverted date range with the range named. Build dates as the first instant of the local date, including a daylight-saving transition; save and restore `time.Local` in the test and never convert a zero bound. Test an unknown kind, a malformed date, an empty value, filters alone, the inverted range, and a non-UTC zone.

## 2. Keyword search

- [x] 2.1 Compile a filter into one predicate with bound parameters: `(c.path = ? OR instr(c.path, ?) = 1)` for a case-sensitive folder prefix at a `/` boundary, `f.kind IN (...)` with normalised kinds, the heading substring, and the two modification-time bounds. Repeated folders and headings OR their predicate. Add filtered forms of `searchKeyword`, `SearchKeyword`, and `SearchKeywordFor`, with the old forms passing an empty filter. Test each field, a non-ASCII folder, repeated folders and headings, the combination of fields, the full-text match, and that an unfiltered search is unchanged.

## 3. Meaning-based search

- [x] 3.1 Add `Store.ScoreFilteredVectors(ctx, f, query, k, min)`: read the recorded dimensions, reject a query of another size, keep rows with `v.dims = ? AND length(v.blob) = ?`, page by chunk id in one read query per page, score with `vec.ScoreBlob`, keep only `score >= min`, and keep the best `k` with ties by chunk id. Return nothing when `vec.QueryNorm` reports no norm. In the engine, use it when the filter is not empty and the approximate index otherwise. Test keyword-only, hybrid, no match, a broad filter, a mixed-dimension row, a row below `MinCosine`, an all-zero query, and ties; test that an unfiltered question is unchanged.

## 4. Ask

- [x] 4.1 Add `search.Query{Text, Filter}` and `Engine.SearchQuery`, keeping `Search` as a parsing wrapper. Change the `ask.Searcher` interface to `SearchQuery`, and update the engine, the TUI, the command, and the test fakes. In `cmd/idxr/ask.go`, parse after the question is cleaned and before `e.open`; in `ask`, parse for the TUI and return `FilterError` before any model call. Clean the previous question best-effort, clean the history before `BuildPrompt`, and use the clean text for the rerank call; carry `Result.Filters`. Test the clean prompt and rerank messages, a previous question that does not parse, a filtered history question, and the early command error.

## 5. Reporting

- [x] 5.1 Add the `filters` object to `ask --json` with `folder`, `kind`, `heading` initialized to `[]` at document construction, `after` and `before` as `YYYY-MM-DD`, and `question` as typed. Write one line on standard error whenever a filter was applied, including `no_passages`, `no_model`, and `no_room`, in text and JSON mode, and not hidden by `--quiet`. An invalid filter or filters alone exits 2 before any search or model call. Mention the syntax and shell quoting in `askHelp`. Test the object, `filters.kind` for `kind:md`, the line, the quiet case, both usage errors with `[]` filters, `TestAskJSON` and its key list, and update the existing README examples in place: no third JSON block and no executed `sh` block that returns nothing.
- [x] 5.2 Keep the applied filter in a field copied from `Result.Filters` in `onRetrieved`, show it in a row below the transcript, take one row from `transcriptHeight`, and clear the field when a question starts, including a refused one. Test both states and update the recorded screens with `-update`.

## 6. Documentation

- [x] 6.1 Update the README: the syntax table, quoted values and shell quoting, the date meaning (first instant of the local date; file modification time; mail sync time), the case-sensitive folder prefix, the ASCII case folding for headings, the exact-scan cost of a broad filter, that the filter is removed from the model's question, and that filters do not persist across follow-ups.

## 7. Verification

- [x] 7.1 Run `gofmt -l .`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/search ./internal/index ./internal/ask ./internal/tui ./cmd/idxr`.
- [x] 7.2 Run `openspec validate query-filters --strict` and `openspec validate --all --strict`.
