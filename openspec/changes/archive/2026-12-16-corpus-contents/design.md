# Design

## Context

See `proposal.md` for the motivation and
`specs/corpus-contents/spec.md` for the required behavior.

The index already holds what a table of contents needs:

- `files`: every indexed file's path, kind, status, page count, and
  modification time.
- `chunk_sections`: one row per section that produced passages, with its
  heading path, line range, and page.
- The chat's open index and the session's workspace selection.
- The TUI's screen pattern, source view, scrollbar, and mouse dispatch.
- The filter grammar in `internal/search`, applied by both search paths.

No schema change is needed.

## Goals / Non-Goals

**Goals**

- A tree of folders, files, and sections, from the index as it is.
- A contents screen in the chat and an `idxr contents` command.
- Folding, a search line, keyboard and mouse navigation, and both actions:
  open the source, or start a scoped question.
- An exact `file:` filter, used by the scoped question and useful on its own.
- No write, no model, and no indexing from the contents feature.

**Non-Goals**

- A generated Markdown table of contents inside the corpus.
- Editing, moving, or deleting a file from the screen.
- A different tree per source; `Web`, `Google Docs`, `Mail`, and `Database`
  folders are ordinary folders.
- Empty directories and headings with no text, which the index does not hold.
- Page-by-page entries for a PDF; a PDF is one file with a page count.
- Indexing when the index is missing or stale.
- A change to the session store, diagnostics, a configuration key, or the index
  schema. The change adds a filter, a screen, and a command.

## Decisions

### D1. The outline is a read of the index

A new query returns, in one pass, the files and their sections ordered by path
and section ordinal. Folders are derived by splitting each path at `/`; a
folder is not a stored row. Counts are accumulated per folder: files and
sections below it. A file row carries its kind, status, page count, and section
count. A section row carries its heading path, first and last line, and page.
Only a Markdown file's sections are read: the page rows the index stores for a
PDF have `page > 0` and are not part of the outline.

The section list is exactly the Markdown sections that produced passages. A
heading with no text under it, or a file with no text at all, is not invented.
A file with status `no_text`, `unreadable`, or `too_large` still appears, with
its status, because the person should see that the folder contains it.

The query is read-only. The command opens the index read-only; the screen uses
the index the chat already has open. A pending write-ahead log or an older
schema from another run is reported as the other read paths report it, not
recovered or upgraded by writing.

### D2. One model, three renderers

`internal/contents` builds the tree from an index query. The text renderer, the
JSON renderer, and the TUI draw the same nodes. The text renderer prints the
full tree unless `--depth` bounds it. The JSON renderer always emits the whole
tree. The TUI folds and filters the tree in memory; it does not change it.

The nodes are:

```
Folder{ path, name, files, sections, children }
File{   path, name, kind, status, pages, children }
Section{ file, name, heading, first_line, last_line, page }
```

A folder's children are its files and folders in path order. Folders sort before
files at the same level, and names sort without case within each kind. A file's
children are its sections in file order. Names are shown as text with
control characters removed, through the existing safe-text helpers.

### D3. The screen and its scales

The screen is a new `App` screen, opened with `ctrl+o`. It uses the active
workspace and the open index. On open it builds the tree once; while another
screen is shown the index is not reloaded. Returning to the chat keeps the
question field and transcript. Opening the screen again after an index run
builds the tree from the new index.

Folders and files are collapsed at first. The screen renders only the visible
rows; a tree of 100,000 sections still has only the expanded rows in memory as
rows, while the node model is held whole. The scrollbar follows the visible row
window, as the transcript's does. The search line filters the node model:
a file matches by path, a section by heading path, without case for the letters
A to Z; a matching descendant keeps its ancestors visible and unfolded.
Clearing the line restores the fold state and selection from before the search.

`/` focuses the search line. While it is focused, text goes to the line, `esc`
clears it and returns focus to the tree, `enter` keeps it and returns focus, and
`ctrl+u` clears it. The tree's single-letter keys act only when the tree has
focus.

### D4. Keys and mouse

Keyboard: `up`/`down` move over visible rows; `right` unfolds, `left` folds or
moves to the parent when already folded (the usual tree convention, beyond the
two folding keys discussed); `enter` folds or unfolds a folder and opens a file
or section; `/` focuses the search line; `a` starts the scoped question; `esc`
closes while the tree has focus; `ctrl+o` closes too.

Mouse: the wheel scrolls. A click is resolved to the row under the pointer.
A click on a folder or file selects it and folds or unfolds it. A click on a
section selects it. The scrollbar track pages and the thumb drags, as on the
transcript and source view. A click outside a row and the scrollbar does
nothing.

Bubble Tea does not report a double click. The screen records the last click's
row and time, and treats a second click on the same row within a short interval
as a double click. On a section or file the second click opens the source; the
first click on a file already folded it. On a folder the first click folded it
and the second is ignored, so a double click on a folder folds or unfolds once.
A single click on a section selects it; a double click opens it.

`ctrl+o` is free in the chat. The text field uses `ctrl+t` for transpose and
the other keys already named in the README; the chat handles `ctrl+o` before
the field sees it, as it handles `ctrl+g` and `ctrl+l`.

### D5. Opening a source

The source view gains a second kind of entry: a contents location with the file
path, kind, heading, line range, or page, rather than a citation `search.Hit`.
The view loads the file, positions at the locator, and marks the range. It does
not run the citation hash and text comparison, so an outline entry never shows
the stale-citation banner; it shows the file as it is. It hides the citation
number and the citation copy, export, and bookmark actions, which need a
citation, and keeps the editor and scroll keys. Its `from` is a new contents
screen value; the source update gains a branch that returns to the contents
screen and restores the selected row. A file whose status is not `ok` has no
source text: the screen shows its status and does not open the view.

### D6. The scoped question

`a` builds an `index.Filter` from the selected row and writes
`search.FilterText(filter)` followed by a short question:

| Row | Filter | Words |
|---|---|---|
| Folder | `folder:<path>` | `what is in this folder?` |
| File | `file:<path>` | `what does this say?` |
| Section | `file:<path>` and `section:<heading>` | `what does this say?` |

`FilterText` leaves a plain value bare and quotes one that holds whitespace or
punctuation; it escapes a quote or a backslash inside a quoted value. A folder
such as `projects/alpha` is therefore bare, a file such as `notes/plan.md` is
quoted because of the dot, and a heading with a space is quoted. The question is
put in the field, not sent. The field is focused and the cursor is at the end.
A stored path or heading path is one line, so a line break cannot reach this
writer from the index.

### D7. The `file:` and `section:` filters

A file filter is an exact path as the index stores it: relative to the indexed
folder, with `/` between parts, compared case for case. It is not a prefix;
`folder:` already means a prefix. Repeated file values are alternatives. A file
filter combines with every other field by AND. The predicate is a bound
parameter in the same SQL condition the other fields use, so the keyword search
and the exact vector scan see it with no change to either path.

A section filter is a whole heading path as the index stores it, also compared
case for case. It is exact, not a prefix or a substring: `section:"Pricing"`
does not match `Pricing / Decision`, and `section:"Pricing / Decision"` does not
match `Pricing / Decision notes`. An empty quoted value, `section:""`, is the
text before a file's first heading. The existing `heading:` filter keeps its
meaning as a part of a heading path; a section question uses `section:` so it
cannot reach a parent, child, or sibling.

`file:` and `section:` join `FilterText`, the JSON `filters` object, the text
filter line, and the README table.

The contents starter uses `file:` so a selected file is exact even when another
file shares a heading. A PDF has no heading, so its starter uses `file:` alone.

### D8. The command

`idxr contents` is a read-only command beside `index` and `ask`. It accepts
`--workspace`, `--json`, and `--depth N`; it refuses `--folder` and a positional
argument, and ignores `IDXR_FOLDER`, because the outline is of a workspace's
index and a folder for one run has no saved workspace. `--depth` is a positive
integer and bounds the text tree only: 1 shows the root entries, 2 adds their
children, and so on. With `--json`, `--depth` is a usage error because the JSON
form is always complete.

The command does not use `session.Open`: that opens the index read-write, takes
the write lock, builds the model clients, and applies the egress rule. It loads
the configuration, selects the workspace, resolves its folder with the existing
checks, and opens the index with `index.OpenReadOnly`. It therefore takes no
lock file, opens no model, and sends nothing. `IDXR_FOLDER` is ignored by
selecting the workspace folder directly. A pending write-ahead log or an older
schema is an error, not repaired by the command.

The text renderer is a tree with two spaces per level and a count on a folder or
file row. The text form has no fold state, so it has no fold marker. It writes
nothing to standard error unless there is a warning or an error, as the other
commands do. A usage error writes its message to standard error in text mode,
and the failure document with `--json`.

### D9. The JSON document

```json
{
  "version": 1,
  "command": "contents",
  "ok": true,
  "workspace": "default",
  "folder": "/home/you/notes",
  "nodes": [
    {
      "type": "folder",
      "name": "projects",
      "path": "projects",
      "files": 12,
      "sections": 84,
      "children": [
        {
          "type": "file",
          "name": "plan.md",
          "path": "projects/plan.md",
          "kind": "markdown",
          "status": "ok",
          "pages": 0,
          "children": [
            {
              "type": "section",
              "name": "Pricing / Decision",
              "file": "projects/plan.md",
              "heading": "Pricing / Decision",
              "first_line": 5,
              "last_line": 30,
              "page": 0
            }
          ]
        }
      ]
    }
  ],
  "error": ""
}
```

A folder's `sections` count includes its descendants. A file's `pages` is 0 for
Markdown. A section's `page` is 0 for Markdown. A failure, including a usage
failure with `--json`, still writes the document, with `ok` false and `error`
set.

### D10. Bounds and safety

The outline is built from the index, so it is bounded by the index's own limits:
100,000 documents, the per-file chunk limits, and the section cap. The text and
JSON renderers walk the model once; the TUI renders only visible rows. Paths,
headings, statuses, and names are cleaned with the safe-text helpers before
they reach a terminal or a document, so a file name cannot move the cursor or
write an escape sequence. The command writes nothing, and the screen never
changes a file, the index, or a conversation.

An index of the current schema is read. An older supported schema is not
upgraded by contents; the command reports it and names `idxr index`, which
upgrades it. The screen uses the chat's index, which the chat has already
upgraded when it opened and indexed.

A missing index is an error with the next step (`idxr index`). A pending
write-ahead log is the same error the read-only index path already gives. A
damaged index is reported, not repaired, because repairing writes.

## Decisions made while applying

These were open when the change was applied. Each was decided then, without
a further question, and is recorded here for review.

- **A1. `postgres-source` was not on main when this change was applied.** The
  `headless-commands` delta was written as if `db` existed. The apply did not
  implement `db` and did not edit the delta. `postgres-source` is now applied
  and archived first, and this change's delta matches the new main spec, so
  `db` and `contents` both survive.
- **A2. A section with no heading.** The index stores `""` for the text
  before a file's first heading. The node keeps `heading` `""` and takes the
  name `(no heading)`. Its scoped question uses `section:""`, the exact empty
  heading path.
- **A3. A `file:` value is used as written.** Nothing is trimmed and no `./`
  or trailing `/` is dropped; only an empty value is refused, so a name that
  is only spaces can be named. A value that needs it is quoted by
  `FilterText`; a bare value has no escape.
- **A4. The escape.** Inside a quoted value `\"` and `\\` are the two
  escapes. A backslash before any other character is a backslash, so a value
  written before this change, such as `folder:"C:\notes"`, reads as it did.
  The one value that reads differently is one that holds `\\` or `\"`
  already. A value that ends at a backslash, or whose only quote was
  escaped, is refused, and the reason names the escape.
- **A5. The text form.** A row ends with its count in brackets: a folder's
  files and sections, a file's sections or pages or its status in words, a
  section's lines. An index with no file prints no row, says so on standard
  error, and exits 0; the document then holds an empty `nodes`.
- **A6. Values in the document are exact.** `path`, `file`, `name`, and
  `heading` are the stored values, written with JSON escapes by the shared
  document writer, so a path in the document is the value `file:` takes. The
  text form and the screen clean them for display.
- **A7. The screen reads the index in a command.** `Update` never blocks in
  this program, and the outline of a large index takes a moment, so the
  screen opens with "Reading the index…" and fills when the read returns. A
  result that arrives after the screen was closed is dropped.
- **A8. The search.** A file that matches by its path is shown folded and
  keeps all its sections; a section that matches by its heading path unfolds
  its file and its folders. A fold made during a search is discarded when
  the line is cleared, with the rest of the search state. `up` and `down`
  move the selection while the line has the keyboard, and a paste goes to
  the line. The line holds at most 200 characters.
- **A9. More keys than the spec lists.** `k`/`j`, `h`/`l`, `pgup`/`pgdn`,
  and `home`/`end` also move, as in the other screens. `ctrl+c` quits, as it
  does from the history screen.
- **A10. The double click.** Two left clicks on the same screen row within
  500 ms. The second belongs to the row the first was on, even when the
  first click folded it and another row slid under the pointer in a scrolled
  tree. A key or a scroll between the two ends the pair, and a third click
  is the first of the next pair.
- **A11. The scoped question replaces the field.** The spec says what the
  field holds, so the text that was there is replaced; it is added to the
  recall, so `up` brings it back. A name the field cannot hold exactly (a
  line break, a control character, or more than the field's 2,000
  characters with the words) is not written, and the screen says so: a
  filter with a changed value would name another file. The question is
  also parsed before it is written, and refused when it does not read back
  as the row's filter, as for a folder whose name is only spaces.
- **A12. The hint row.** Before any answer the row reads `enter ask ·
  ctrl+o contents · ctrl+l history · ctrl+g workspaces · ctrl+c quit` at 80
  columns, and names `ctrl+r reindex` again from 97 columns. `ctrl+r` gave
  way because the empty chat is where the map is wanted. With an answer the
  row is as before and names `ctrl+o` from 98 columns.
- **A13. A source opened from the tree.** The file as it is now, through the
  folder root. It has a notice only when the file cannot be read, or is
  shorter than the section's lines. `y` does nothing there. A file whose
  status is not `ok` shows its status in words in the footer line; the
  reason the index recorded is not shown, since the outline does not read
  it.
- **A14. The starter words and keyword search.** `what does this say?` is
  what the spec puts in the field. With keyword search alone those words
  match almost no note, so sending the starter unchanged finds nothing; a
  meaning-based search answers it. The words were kept, and the README says
  to replace them. A later change could choose words per search mode.
- **A15. The thumb drag is proportional.** The tree moves as far through its
  rows as the pointer moved along the track, and at least a row per row.
- **A16. `filters.file` in the `ask` document** is a new key in a version 1
  document. It is an addition, so the version stays 1; a test that pinned
  the exact object was updated.

## Risks / Trade-offs

- **Heading paths are flat strings.** The index stores `A / B`, not heading
  levels, and it drops a section with no text. The tree shows the heading path
  as the index has it; a true heading tree would need a schema change or a
  second parse of every file.
- **A large tree is a large JSON document.** The JSON form is complete by
  design; a script that wants a part can filter it or use `--depth` in the text
  form. A future `--depth` for JSON can be added if needed.
- **Double clicks are tracked by the screen.** There is no terminal-level
  double click; a very slow double click becomes two single clicks and folds
  twice.
- **The screen shows the index as it was when opened.** A re-index in another
  process is not reflected until the screen is reopened.
- **`ctrl+o` is also the setup screen's browse key.** The screens are separate,
  so the key does not collide.
- **The command is a second read path.** It must not reuse `session.Open`, or
  it would write the index and apply the egress rule. A small resolver and
  `index.OpenReadOnly` keep it read-only and offline.
- **This change and `postgres-source` touch the same `headless-commands`
  requirements.** `postgres-source` is archived first, and this change's
  headless delta is aligned with the new main spec, so both `db` and `contents`
  survive.

## Migration Plan

The feature adds a screen, a command, and a filter. It needs no configuration
key and no schema change. An index of the current schema is read as it is. An
older supported schema is not upgraded by contents: the command reports it and
names `idxr index`, which upgrades it. An existing index requires no re-index
for the current schema.

The `headless-commands` delta is aligned with the main spec after
`postgres-source` archived, so the two changes do not overwrite each other.

## Open Questions

- A cross-file topic view (headings grouped by name across files) is deferred.
- A page-level entry for a PDF, and a `page:` filter, are deferred.
- A generated Markdown table of contents inside the corpus is not planned.
