# Tasks

## 1. The managed folder and state

- [x] 1.1 Add `internal/web` with the state at `<workspace>/Web/.idxr-web.db`: the `meta`, `seeds`, `pages`, and `links` tables, foreign keys on, a rollback journal (not a write-ahead log), a busy timeout, mode 0600 in a folder created 0700, the state version, the last sync, and the last error. Treat the state as untrusted: check the schema objects, move a damaged file aside and report it, refuse a newer version, and report that a damaged state loses the seed list. Test the modes, the cascade, the version, the damaged file, the newer one, and the lost-list report.
- [x] 1.2 Add the lock: an exclusive non-blocking lock taken by `add`, `remove`, and `sync`, not by `status` or `--dry-run`; a second writer exits 1. Test two opens that try to write and the one that is refused.
- [x] 1.3 Add the records: add and remove a seed, list seeds and pages in add order, record a page by its final URL with its file, title, body hash, size, modification time, ETag, last-modified time, fetch time, status, and error, and record a link row by its found URL and its final URL before the page exists. Test a round trip, two seeds that share a final URL, a link row with no page yet, and the query that names the pages a removal would take.

## 2. Fetching

- [x] 2.1 Add the fetcher: http and https only, at most five redirects with the final URL, a user agent that names idxr, a 30-second timeout, a counted 5 MiB read, a 200,000-node parse limit, `text/html` and `application/xhtml+xml` only. Test a redirect, the redirect limit, a non-HTML response, an oversized body, the node limit, a timeout, and a page that fails while the run continues.
- [x] 2.2 Add `robots.txt`: one fetch per host per run, the `idxr` or `*` group, the longest `Allow` or `Disallow`, `Crawl-delay` at most ten seconds, 404 allows, 401 and 403 refuse the host and keep its pages, 5xx skips the host and keeps its pages, and the check applies to every redirect target. The cap of 5000 rules is per group, and a group over it refuses the host. Add the one-second wait, one request at a time, and the conditional request. Test each status, the cap, a large group for another crawler, a disallowed redirect, and a 304.

## 3. Extraction

- [x] 3.1 Add the reader: decode the declared character set, parse, drop scripts, styles, navigation, forms, frames, and hidden nodes, and choose the main text from the page's one `article`, `main`, `[role=main]`, or the deepest container that still holds two thirds of the text that is not link text, without descending into a table. Test a Windows-1252 page, a menu and footer, a script-only page, a page with no article, a table with no article, and the node limit.
- [x] 3.2 Add the Markdown writer for headings, paragraphs, lists, quotes, code, tables, links, emphasis, line breaks, and images, with absolute http or https links and the title from `title`, the first heading, or the URL; the title is one line, control characters removed, at most 200 characters. Test each element, a relative link, a fragment, `javascript:`, and a long title.

## 4. The page files

- [x] 4.1 Write a page as `# title`, the final URL, and the body; name it from the folded ASCII title slug and eight hex digits of the normalized final URL, with `page` for an empty slug and `cafe` for `Café`, and write it through a hidden temporary file at mode 0600 that is renamed into place and cleaned at the start of a sync. Test the header, the names, both slug cases, the mode, the atomic replacement, and that the only new entries are `Web` and the hidden files it owns.
- [x] 4.2 Rename a page when its title changes and remove the old file, remove a page on 404 or 410, remove a page the state held at the start that no seed or link keeps, remove no page when the run made a new state, remove a linked page no seed keeps, adopt a generated file whose header and name agree when the state is lost, leave and report a user file, refuse to overwrite an unrecorded file or one whose header names another URL, refuse to remove an unrecorded path, and check every path through `os.Root`. Test each case, including an edited file written again.

## 5. Sync

- [x] 5.1 Add the sync: fetch seeds in add order, take same-host main-text links in document order at most 50 per seed, fetch at most 200 pages, write each link row when found, replace a seed's rows only after its fetch, extraction, and writes succeed, keep a failed seed's rows, keep a 304 seed's rows and fetch its linked pages, write the files, and build the summary with the considered and dropped counts. Test a seed and its links, a failed link retried, two seeds on one page, a changed page, a gone page, a temporary failure, a disallowed page, a 304, and both caps.
- [x] 5.2 Add `--dry-run`: fetch and extract, report the additions, updates, and removals, and create no folder, no lock, no file, and no row. Test a workspace with no `Web` folder and an existing one, and that `status` creates nothing either.

## 6. The commands

- [x] 6.1 Add `idxr web add|remove|sync|status`, dispatch `web`, add `./web` to the folder rule, accept `--workspace` and `--json` on each and `--dry-run` on sync, refuse `--folder` and a positional argument, and ignore `IDXR_FOLDER`. Open the configuration and the workspace folder only: no index, no model client, no egress refusal. Print the summary on standard output and progress and problems on standard error. Test each subcommand, the JSON keys including `last_error`, `considered`, and `dropped`, a duplicate add, an invalid URL, a remove of a non-seed, no configuration, no workspace, an unknown workspace, an unconfirmed remote model, no index created, and the statuses.
- [x] 6.2 Test that indexing the workspace reads the page files and skips the hidden state, its journal, and its lock, by counting the indexed files and checking the state name is absent.

## 7. Documentation

- [x] 7.1 Add the README section on the web source: the `Web` folder and hidden state, the seed list living there and lost with it, one-level same-host links, robots and the delay, the reader, the file form, updates and removals, the dry run, the limits, and the commands. Correct the existing promises that idxr writes nothing inside the folder in the five places that state it, including the storage table's "nothing is written anywhere else" and the egress sentence, add the command list entry, and add `web --help`.

## 8. Verification

- [x] 8.1 Run `gofmt -l cmd internal`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/web ./cmd/idxr`.
- [x] 8.2 Run `openspec validate web-source --strict`, `openspec validate --all --strict`, and `openspec validate --archived --strict`.

## 9. Review fixes

- [x] 9.1 Keep a table whole: a table, a row, and a cell are not containers for the main-text search, so the walk stops above the table and the writer renders it with all its rows and links. Test a page with no article whose first row or one cell holds most of the words.
- [x] 9.2 Keep the `robots.txt` rule budget per group, and refuse a group that is over it, so another crawler's large group cannot allow everything. Test a large group for another crawler before the group for this tool.
- [x] 9.3 Diagnose a hot journal: a read-only open reports the interrupted run and names `idxr web sync`, and the next writing open repairs it in place. Test the pair a killed run leaves behind.
- [x] 9.4 Treat an existing state file of zero bytes as damage, so it is moved aside and reported like any other file that cannot be read. Test it.
- [x] 9.5 Name the added scope in the proposal and the spec: the public-address rule, the text escaping, the adopted-page retention, the 1000-URL cap, and the 2048-byte URL limit. Name web and sessions in the help sentence about `--folder`.
- [x] 9.6 Report a lost state in `web add`: when the `Web` folder is there and the state file is not, the new state is made and the report says any added URLs are gone, before a later sync could see a healthy state. Test a deleted state and a first add to a new folder.
