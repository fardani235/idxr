# Tasks

## 1. The outline query and the `file:` filter

- [ ] 1.1 Add a read-only outline query to `internal/index` that returns every file with its path, kind, status, page count, and, for a Markdown file, its sections in file order (heading path, first and last line, page). Exclude the PDF page rows (`page > 0`). Add the folder path and count derivation in the contents layer. Verify with tests for a Markdown file with several sections, a PDF, a file with no text, nested folders, and the file and section counts.
- [ ] 1.2 Add `Files` to `index.Filter`: an exact relative path, compared case for case, repeated values as alternatives, combined with the other fields by AND, compiled to bound parameters in the same predicate used by keyword and vector search. Add `file:` to the search parser and `FilterText`, and to the ask outcome. Add the quoted-value escape for a quote and a backslash in the parser and `FilterText`. Verify an exact match, a prefix that does not match, a different case, two alternatives, `file:` with `heading:`, a quoted path, a path with a quote or backslash, and both search paths.
- [ ] 1.3 Add the `file` field to the terminal filter line and the README filter table, with the exact-path rule and the quoting rule for a path that holds a space, punctuation, a quote, or a backslash. Verify the line shows a file filter and a quoted path.

## 2. The contents package

- [ ] 2.1 Add `internal/contents`: build the node model from the outline query, with folders before files and sections in file order. Implement the text renderer (indentation, counts, `--depth N`) and the complete JSON document with the agreed keys. Verify full text, a bounded depth, the JSON tree, an empty index, a usage failure document, and a name with control characters.

## 3. The command

- [ ] 3.1 Add `idxr contents` with `--workspace`, `--json`, and `--depth N`; refuse `--folder` and a positional argument; ignore `IDXR_FOLDER`; dispatch `contents` and add `./contents` to the folder rule. Use a small workspace resolver and `index.OpenReadOnly`, not `session.Open`: open no model, apply no egress refusal, take no lock, and write nothing. Verify the text and JSON output, a usage failure with `--json` (one document with `error`), the active and selected workspace, no index (exit 1 naming `idxr index`), an older schema, a pending write-ahead log, a damaged index, no workspace (exit 1 naming the setup screen), an unknown workspace, a bad depth, depth with `--json`, `--folder`, a positional argument, `IDXR_FOLDER` ignored, and the exit statuses.
- [ ] 3.2 Add `file:` to the `ask` filter help in `cmd/idxr/ask.go` and to the main `idxr` usage text and folder rule in `cmd/idxr/main.go` for the `contents` command. Verify the help and usage text name the new filter and command.

## 4. The contents screen

- [ ] 4.1 Add the TUI screen model and rendering: the expandable tree, folders and files collapsed by default, counts, scrolling, the scrollbar, the search line that matches paths and headings without case and reveals ancestors, and the empty-index message. Add `/` to focus the search line, text to it while focused, `esc` to clear it and return focus, `enter` to keep it and return focus, and `ctrl+u` to clear it. Verify opening, folding and unfolding, counts, a long tree, search by path and heading, the search focus keys, clearing, no match, and the empty message.
- [ ] 4.2 Add the keys and mouse: `up`/`down`, `right`/`left` (including `left` to the parent), `enter` folding or unfolding a folder and opening a file or section, `a` starting the scoped question, `esc` closing; wheel scrolling; click on a folder or file selecting and folding; click on a section selecting; double click opening a file or section (including a section and a no-text file); the second click of a double on a folder not folding again; scrollbar track paging and thumb dragging; a click elsewhere doing nothing. Verify each with the TUI test harness, including the double-click tracking.
- [ ] 4.3 Add source opening from the tree through a contents source request, not a synthetic citation: a section opens at its locators, a Markdown file at its first section, a PDF at page 1, and a file whose status is not `ok` shows its status without opening. Hide the citation number and the citation copy, export, and bookmark actions, and do not show the stale-citation banner. Add the contents value to the source view's `from` screen and return with the same selection. Verify each.
- [ ] 4.4 Add the scoped question: `folder:<path>` for a folder, `file:<path>` for a file, and `file:<path> heading:<heading>` for a section, each followed by the agreed words; focus the field with the cursor at the end and send nothing. Verify each row kind, a path or heading that needs quoting, and a value holding a quote or backslash.

## 5. Chat integration

- [ ] 5.1 Add `ctrl+o` in the chat to open the contents screen, and `esc` or `ctrl+o` to close it with the question field and transcript unchanged. An answer in flight SHALL continue. Add the key and the screen to the hint row where room allows, and verify opening, closing, a field with text, and an answer that keeps writing.
- [ ] 5.2 Verify the screen uses the active workspace, shows another workspace after `ctrl+g`, and rebuilds after a re-index when it is opened again.

## 6. Documentation

- [ ] 6.1 Add the contents section to the README: the screen, `ctrl+o`, folding, search, keys, mouse, the scoped question, the `idxr contents` command with `--depth`, `--json`, and the JSON example. Add `file:` to the filter table, the filter prose (exact path, case, repeats, escaped quote), and the `ask --json` example. Update the key table, the wheel and scrollbar paragraphs, the command list, `idxr contents --help`, and the environment table's folder-variable exception. Verify the documented commands run as written and the README tests pass.

## 7. Integration checks

- [ ] 7.1 Run `gofmt -l cmd internal`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/contents ./internal/index ./internal/search ./internal/ask ./internal/tui ./cmd/idxr`. Verify all pass.
- [ ] 7.2 Run `openspec validate corpus-contents --strict`, `openspec validate --all --strict`, and `openspec validate --archived --strict`. Verify all pass.

## Workflow follow-up

- Review the change before implementation.
- Archive `postgres-source` first, then rebase this change's `headless-commands` delta on the new main spec, so both `db` and `contents` survive.
- Apply the change, then archive it after review and verification.
