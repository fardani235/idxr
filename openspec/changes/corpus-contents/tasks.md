# Tasks

## 1. The outline query and the `file:` filter

- [x] 1.1 Add a read-only outline query to `internal/index` that returns every file with its path, kind, status, page count, and, for a Markdown file, its sections in file order (heading path, first and last line, page). Exclude the PDF page rows (`page > 0`). Add the folder path and count derivation in the contents layer. Verify with tests for a Markdown file with several sections, a PDF, a file with no text, nested folders, and the file and section counts.
- [x] 1.2 Add `Files` and `Sections` to `index.Filter`: a file is an exact relative path and a section is a whole heading path (an empty section is the text before the first heading), both compared case for case and not as a prefix, repeated values as alternatives, combined with the other fields by AND, compiled to bound parameters in the same predicate used by keyword and vector search. Add `file:` and `section:` to the search parser and `FilterText`, and to the ask outcome. Add the quoted-value escape for a quote and a backslash in the parser and `FilterText`. Verify an exact file match, a prefix that does not match, a different case, two alternatives, a file with a heading, a section beside its parent, child, and a sibling with a shared prefix, the empty section, a quoted path, a path with a quote or backslash, and both search paths.
- [x] 1.3 Add the `file` and `section` fields to the terminal filter line and the README filter table, with the exact-path and exact-heading rules and the quoting rule for a value that holds a space, punctuation, a quote, or a backslash. Verify the line shows both filters and a quoted path.

## 2. The contents package

- [x] 2.1 Add `internal/contents`: build the node model from the outline query, with folders before files and sections in file order. Implement the text renderer (indentation, counts, `--depth N`) and the complete JSON document with the agreed keys. Verify full text, a bounded depth, the JSON tree, an empty index, a usage failure document, and a name with control characters.

## 3. The command

- [x] 3.1 Add `idxr contents` with `--workspace`, `--json`, and `--depth N`; refuse `--folder` and a positional argument; ignore `IDXR_FOLDER`; dispatch `contents` and add `./contents` to the folder rule. Use a small workspace resolver and `index.OpenReadOnly`, not `session.Open`: open no model, apply no egress refusal, take no lock, and write nothing. Verify the text and JSON output, a usage failure with `--json` (one document with `error`), the active and selected workspace, no index (exit 1 naming `idxr index`), an older schema, a pending write-ahead log, a damaged index, no workspace (exit 1 naming the setup screen), an unknown workspace, a bad depth, depth with `--json`, `--folder`, a positional argument, `IDXR_FOLDER` ignored, and the exit statuses.
- [x] 3.2 Add `file:` and `section:` to the `ask` filter help in `cmd/idxr/ask.go`, and `file:` and `section:` to the main `idxr` usage text and the `contents` help in `cmd/idxr/contents.go`. Verify the help and usage text name the filters and the command.

## 4. The contents screen

- [x] 4.1 Add the TUI screen model and rendering: the expandable tree, folders and files collapsed by default, counts, scrolling, the scrollbar, the search line that matches paths and headings without case and reveals ancestors, and the empty-index message. Add `/` to focus the search line, text to it while focused, `esc` to clear it and return focus, `enter` to keep it and return focus, and `ctrl+u` to clear it. Verify opening, folding and unfolding, counts, a long tree, search by path and heading, the search focus keys, clearing, no match, and the empty message.
- [x] 4.2 Add the keys and mouse: `up`/`down`, `right`/`left` (including `left` to the parent), `enter` folding or unfolding a folder and opening a file or section, `a` starting the scoped question, `esc` closing; wheel scrolling; click on a folder or file selecting and folding; click on a section selecting; double click opening a file or section (including a section and a no-text file); the second click of a double on a folder not folding again; scrollbar track paging and thumb dragging; a click elsewhere doing nothing. Verify each with the TUI test harness, including the double-click tracking.
- [x] 4.3 Add source opening from the tree through a contents source request, not a synthetic citation: a section opens at its locators, a Markdown file at its first section, a PDF at page 1, and a file whose status is not `ok` shows its status without opening. Hide the citation number and the citation copy, export, and bookmark actions, and do not show the stale-citation banner. Add the contents value to the source view's `from` screen and return with the same selection. Verify each.
- [x] 4.4 Add the scoped question: `folder:<path>` for a folder, `file:<path>` for a file, and `file:<path> section:<heading>` for a section, each followed by the agreed words; focus the field with the cursor at the end and send nothing. Use `section:""` for a section with no heading. Verify each row kind, a path or heading that needs quoting, a value holding a quote or backslash, and a section whose parent or child shares its prefix.

## 5. Chat integration

- [x] 5.1 Add `ctrl+o` in the chat to open the contents screen, and `esc` or `ctrl+o` to close it with the question field and transcript unchanged. An answer in flight SHALL continue. Add the key and the screen to the hint row where room allows, and verify opening, closing, a field with text, and an answer that keeps writing.
- [x] 5.2 Verify the screen uses the active workspace, shows another workspace after `ctrl+g`, and rebuilds after a re-index when it is opened again.

## 6. Documentation

- [x] 6.1 Add the contents section to the README: the screen, `ctrl+o`, folding, search, keys, mouse, the scoped question, the `idxr contents` command with `--depth`, `--json`, and the JSON example. Add `file:` and `section:` to the filter table and the filter prose (exact path and section, case, repeats, escaped quote, `section:""`), the `ask --json` example, the key table, the wheel and scrollbar paragraphs, the command list, `idxr contents --help`, and the environment table's folder-variable exception. Verify the documented commands run as written and the README tests pass.

## 7. Integration checks

- [x] 7.1 Run `gofmt -l cmd internal`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/contents ./internal/index ./internal/search ./internal/ask ./internal/tui ./cmd/idxr`. Verify all pass.
- [x] 7.2 Run `openspec validate corpus-contents --strict`, `openspec validate --all --strict`, and `openspec validate --archived --strict`. Verify all pass.

## Apply notes

- Applied on main as it was at `d2b2b24`, where `postgres-source` is proposed but not implemented (0 of its tasks are done). The code therefore has no `db` command, while this change's `headless-commands` delta names `db` in three requirements. The delta was left as written and the code follows everything in it that concerns `contents`. Before this change is archived, either `postgres-source` is applied and archived first, or the delta is rebased to drop `db`; archiving it as it is would put `db` into the main spec without the command. See "Decisions made while applying" in `design.md`.
- 7.1 ran as written, with one environment note: the tmux tests need a short socket directory here (`TMUX_TMPDIR=/run/user/$UID`), because the session's temporary directory is longer than a Unix socket path may be. `TestRecallIsMemoryOnly` in `internal/tui` fails intermittently on the base commit too (7 of 15 runs before this change, 5 of 15 after); it is not touched by this change.
- Recorded screens that changed, all in the hint row only: `internal/tui/testdata/program_keyword.golden`, `program_local.golden`, and `cmd/idxr/testdata/e2e_keyword.txt`, `e2e_local.txt`, `e2e_field.txt`.

## Workflow follow-up

- Review the change before implementation.
- Archive `postgres-source` first, then rebase this change's `headless-commands` delta on the new main spec, so both `db` and `contents` survive.
- Apply the change, then archive it after review and verification.
