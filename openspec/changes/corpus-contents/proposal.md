# Proposal

## Why

As a workspace grows, the chat starts with an empty question field and no map of
what is indexed. A person sees a file and passage count, but not the files,
folders, or headings behind them, so they do not know what the corpus holds or
what they can ask. The index already records every path and heading path.
Showing that as a table of contents turns the corpus into something a person can
browse and question.

## What Changes

- Add a Contents screen to the chat, opened with `ctrl+o`. It shows an
  expandable tree of folders, files, and Markdown sections, with file and
  section counts, a search line, folding, keyboard navigation, and mouse
  support.
- `enter` opens the selected file or section in the source view; `a` starts a
  scoped question about the selected folder, file, or section.
- Add `idxr contents` with `--workspace`, `--json`, and `--depth N`. The text
  form prints the full tree by default and `--depth N` bounds it; the JSON form
  is always complete. The command reads the index as it is, opens no model, and
  runs no indexing.
- Add a `file:` question filter: an exact relative path, matched case for case,
  repeatable as alternatives, applied before ranking in both keyword and
  meaning-based search.
- Add a `section:` question filter: a whole heading path, matched case for case,
  exact rather than a prefix or substring. `section:""` is the text before a
  file's first heading. The existing `heading:` filter keeps its substring
  meaning.
- A scoped question uses `folder:` for a folder, `file:` for a file, and
  `file:` plus `section:` for a section, followed by real words.
- The tree shows PDFs as files with a page count, and files that produced no
  text with their status. Sections are the heading paths the index stores, in
  file order.
- If there is no index, the command says so and names `idxr index`. The screen
  shows an empty index when the workspace has no files.

## Capabilities

### New Capabilities

- `corpus-contents`: the outline built from the index, the expandable contents
  tree, folding, search, keyboard and mouse behavior, the scoped question, and
  the `contents` command with its text and JSON forms.

### Modified Capabilities

- `corpus-indexing`: the filter grammar gains `file:`, an exact relative path,
  `section:`, a whole heading path, and an escape for a quote or backslash
  inside a quoted value.
- `headless-commands`: `contents` joins the non-interactive entry points; its
  standard output and safety rules; the `ask` JSON `filters` object gains
  `file`.
- `cited-chat`: the chat opens the contents screen with `ctrl+o`, and the mouse
  wheel scrolls the tree.
- `configuration`: a folder for one run does not apply to `contents`, which uses
  the selected workspace and ignores `IDXR_FOLDER`.
- `workspaces`: `contents` selects a workspace and refuses a folder like the
  other non-interactive commands.

## Impact

- A new `internal/contents` package: the outline model built from the index and
  the text and JSON forms.
- `internal/index`: a read-only query that returns files and their sections for
  the outline, and the `file:` and `section:` fields in the filter predicate.
- `internal/search`: `file:` and `section:` in the filter parser, the
  quoted-value escape, and the filter text.
- `internal/ask`: the filter carried in the outcome.
- `cmd/idxr/ask.go`: the `file` value in the JSON `filters` object and the
  filter help text.
- `cmd/idxr/contents.go`: the command, its help, and `dispatch` gains
  `contents`; `./contents` joins the folder rule.
- A small workspace resolver for the command, like the source commands' one,
  so it opens the index read-only and does not build model clients or apply the
  egress rule.
- `internal/tui`: the contents screen, its keys, its search line, and its mouse
  handling; `ctrl+o` opens it from the chat; the source view gains an entry for
  a contents location and returns to it.
- The README: the contents screen and command, the `file:` and `section:`
  filter rows and prose, the `ask --json` example, the key and mouse tables, and
  the folder variable exception.
- The index schema needs no change: the files and `chunk_sections` tables
  already hold what the outline shows.
- Tests for the outline query, the tree, folding, search, keys, mouse, the
  scoped question, `file:` and `section:` in both search paths, the
  quoted-value escape, and the command.
