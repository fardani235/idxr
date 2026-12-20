# corpus-contents Specification

## Purpose

Shows the indexed corpus as a table of contents, so a person can see what is
there and start a question about a folder, file, or section instead of facing an
empty field.

## Requirements

### Requirement: The corpus outline

The outline SHALL be built from the index as it is: every indexed file with
its path, kind, status, page count, and, for Markdown files, sections in file
order with heading path and line range. Folders SHALL be derived from file
paths. A PDF SHALL appear with page count and no sections; text, HTML, DOCX,
and EPUB files SHALL appear as files with kind and status and no sections. PDF
page rows SHALL NOT be listed as sections. A file with no text SHALL appear
with its status.

#### Scenario: A Markdown file

- **WHEN** the index holds a Markdown file with three sections
- **THEN** the outline has the file and its three sections, in file order, each
  with the heading path and line range

#### Scenario: A PDF

- **WHEN** the index holds a PDF of 12 pages
- **THEN** the outline has the file, its kind, and its page count, and no
  sections

#### Scenario: New document kinds

- **WHEN** the index holds readable text, HTML, DOCX, and EPUB files
- **THEN** the outline has each file with its kind and status and no sections

#### Scenario: A file with no text

- **WHEN** a file was indexed as `no_text`, `unreadable`, or `too_large`
- **THEN** the outline has the file and its status

#### Scenario: Folders

- **WHEN** the index holds `projects/alpha/plan.md` and `notes/inbox.md`
- **THEN** the outline has a `projects` folder holding `alpha`, and a `notes`
  folder, with the file and section counts of each

### Requirement: The contents screen

The chat SHALL show the active workspace's outline as a tree of folders, files,
and sections, collapsed by default. A folder or file row SHALL fold and
unfold; a folder row SHALL show file and section counts, and a file row its
section count, page count, or `document` for a readable non-Markdown, non-PDF
file. The tree SHALL scroll with a scrollbar when it does not fit. An empty
index SHALL say so and name `idxr index`. The tree SHALL rebuild when reopened
after an index run.

#### Scenario: The first view

- **WHEN** the contents screen opens
- **THEN** the top-level folders are shown collapsed with their counts, root
  files are shown with their sections folded, and the active workspace is named

#### Scenario: Another workspace

- **WHEN** the user selects another workspace in the chat and opens the screen
- **THEN** the tree shows that workspace's outline

#### Scenario: Reopened after a re-index

- **WHEN** the user re-indexes, closes the screen, and opens it again
- **THEN** the tree shows the files the new index holds

#### Scenario: A folder unfolds

- **WHEN** the user unfolds a folder
- **THEN** its files and folders appear under it, and the selection stays on
  the folder

#### Scenario: A file unfolds

- **WHEN** the user unfolds a Markdown file
- **THEN** its sections appear under it, in file order

#### Scenario: Counts

- **WHEN** a folder holds files and sections, or a file is a readable text,
  HTML, DOCX, or EPUB document
- **THEN** the folder row shows both counts, and the file row shows its section
  or page count or `document`

#### Scenario: A long tree

- **WHEN** the rows do not fit the screen
- **THEN** the tree scrolls and shows a scrollbar on the right

#### Scenario: An empty index

- **WHEN** the index holds no files
- **THEN** the screen says so and names `idxr index`

### Requirement: The search line

A search line SHALL narrow the tree as the user types, matching file paths and
heading paths without case for the letters A to Z. `/` SHALL focus the line.
While it is focused, typed text goes to it; `esc` SHALL clear it and return
focus to the tree; `enter` SHALL keep it and return focus to the tree; `ctrl+u`
SHALL clear it. A matching section SHALL reveal its file and folders. Clearing
the line SHALL restore the tree, and a line that matches nothing SHALL show no
rows and say so.

#### Scenario: A path matches

- **WHEN** the user types part of a file path
- **THEN** only matching files are shown, with the folders that hold them

#### Scenario: A heading matches

- **WHEN** the user types part of a heading path
- **THEN** the matching sections are shown, with their file and folders

#### Scenario: The line takes the typing

- **WHEN** the search line has focus and the user types `a` or `enter`
- **THEN** the character or new line goes to the line, and no scoped question
  starts

#### Scenario: The line is left

- **WHEN** the search line has focus and the user presses `esc`
- **THEN** the line is cleared and the tree has focus, and the screen stays open

#### Scenario: The line is kept

- **WHEN** the search line has focus and the user presses `enter`
- **THEN** the line keeps its text and the tree has focus

#### Scenario: The line is cleared

- **WHEN** the user clears the search line
- **THEN** the tree returns to its previous folding and selection

#### Scenario: Nothing matches

- **WHEN** the search line matches no path or heading
- **THEN** the tree shows no rows and says that nothing matches

### Requirement: The keyboard

On the contents tree, `up` and `down` SHALL move the selection; `right` and
`left` SHALL unfold and fold a folder or file, and `left` SHALL move to the
parent when the selected row is already folded; `enter` SHALL fold or unfold a
folder and open a file or section; `a` SHALL start a scoped question; `esc`
SHALL close the screen when the tree has focus.

#### Scenario: Move

- **WHEN** the user presses `down` or `up`
- **THEN** the selection moves one visible row

#### Scenario: Fold and unfold

- **WHEN** the user presses `right` on a folded folder, then `left` on it
- **THEN** the folder unfolds and then folds again

#### Scenario: Enter on a folder

- **WHEN** the user presses `enter` on a folder
- **THEN** it folds or unfolds, and nothing opens

#### Scenario: Left on a folded row

- **WHEN** the selected folder is already folded and the user presses `left`
- **THEN** the selection moves to its parent

#### Scenario: Close

- **WHEN** the user presses `esc`
- **THEN** the chat returns with the question field focused and its text intact

### Requirement: The mouse

The wheel SHALL scroll the tree. A left click anywhere on a folder or file row
SHALL select it and fold or unfold it. A left click on a section row SHALL
select it. A double left click on a file or section SHALL open the source. The
second click of a double on a folder SHALL not fold it again. A click on the
scrollbar SHALL page or drag as the transcript does, and a click elsewhere
SHALL do nothing.

#### Scenario: A folder or file click

- **WHEN** the user left clicks a folder or file row
- **THEN** it is selected and folds or unfolds

#### Scenario: A section click

- **WHEN** the user left clicks a section row
- **THEN** it is selected and does not fold

#### Scenario: A double click on a file

- **WHEN** the user double clicks a file row
- **THEN** the file is selected and the source opens at its first section or
  page

#### Scenario: A double click on a section

- **WHEN** the user double clicks a section row
- **THEN** the source opens at that section

#### Scenario: A double click on a file with no text

- **WHEN** the user double clicks a file whose status is not `ok`
- **THEN** the status is shown and the source view does not open

#### Scenario: A double click on a folder

- **WHEN** the user double clicks a folder row
- **THEN** the folder folds or unfolds once, and the second click does not fold
  it again

#### Scenario: The wheel

- **WHEN** the user turns the wheel over the tree
- **THEN** the visible rows move and the question field keeps its text

#### Scenario: The scrollbar track

- **WHEN** the user clicks the scrollbar track
- **THEN** the tree pages toward the click

#### Scenario: The scrollbar thumb

- **WHEN** the user drags the scrollbar thumb
- **THEN** the tree scrolls with the pointer

#### Scenario: A click elsewhere

- **WHEN** the user clicks outside a row and the scrollbar
- **THEN** nothing folds, opens, or scrolls

### Requirement: The scoped question

From the contents screen, `a` SHALL put a scoped question in the field without
sending it, and SHALL focus the field after the words. A folder SHALL use
`folder:`, a file `file:`, and a section `file:` and `section:`, each followed
by words. `section:` SHALL be the whole heading path the index stores;
`section:""` SHALL be the text before the first heading. A value with a space or
punctuation SHALL be quoted, and a quote or backslash inside it escaped with a
backslash.

#### Scenario: A folder question

- **WHEN** the user presses `a` on the folder `projects/alpha`
- **THEN** the field holds `folder:projects/alpha what is in this folder?`

#### Scenario: A file question

- **WHEN** the user presses `a` on the file `notes/plan.md`
- **THEN** the field holds `file:"notes/plan.md" what does this say?`

#### Scenario: A section question

- **WHEN** the user presses `a` on the section `Pricing / Decision` of
  `notes/plan.md`
- **THEN** the field holds `file:"notes/plan.md" section:"Pricing / Decision"
  what does this say?`

#### Scenario: A section with no heading

- **WHEN** the user presses `a` on the section with no heading of
  `notes/inbox.md`
- **THEN** the field holds `file:"notes/inbox.md" section:"" what does this
  say?`

#### Scenario: A value that needs quoting

- **WHEN** the selected folder or heading holds a space, punctuation, a quote,
  or a backslash
- **THEN** the value is quoted and its quote or backslash is escaped

#### Scenario: The question is not sent

- **WHEN** the field holds a scoped question
- **THEN** no search or model call has run, and the user can edit the words

### Requirement: Opening a source

`enter` on a section, and a double click on a section or file, SHALL open the
source view at that section. `enter` on a file SHALL open its first section, a
PDF's page 1, the top of a text, HTML, or DOCX file, or an EPUB's chapter 1. A
file with no text SHALL show its status and SHALL NOT open the source view.
`esc` SHALL return to the contents screen. The view SHALL NOT show a citation
number or offer copy, export, or bookmark actions, because it is not a
citation.

#### Scenario: A section opens

- **WHEN** the user opens a section
- **THEN** the source view shows the file at that section

#### Scenario: A file opens

- **WHEN** the user opens a Markdown file with no section selected
- **THEN** the source view opens at its first section

#### Scenario: A PDF opens

- **WHEN** the user opens a PDF file
- **THEN** the source view opens at page 1 and states the page number

#### Scenario: A document opens at its top

- **WHEN** the user opens a text, HTML, or DOCX file from the contents screen
- **THEN** the source view opens at the top of that document

#### Scenario: An EPUB opens its first chapter

- **WHEN** the user opens an EPUB file from the contents screen
- **THEN** the source view opens chapter 1 and states the chapter number

#### Scenario: A file with no text

- **WHEN** the user opens a file whose status is not `ok`
- **THEN** the screen shows the status and the source view does not open

#### Scenario: No citation actions

- **WHEN** a source opens from a contents entry
- **THEN** no citation number is shown and the citation copy, export, and
  bookmark actions are not offered

#### Scenario: Return

- **WHEN** the user presses `esc` in the source view that a contents entry
  opened
- **THEN** the contents screen returns with the same selection

### Requirement: The contents command

`idxr contents` SHALL print the outline of the selected workspace's index. It
SHALL take `--workspace`, `--json`, and `--depth N`, SHALL refuse `--folder` and
a positional argument, and SHALL ignore `IDXR_FOLDER`. The text form SHALL print
the full tree by default, and `--depth N` SHALL bound the levels it prints. The
JSON form SHALL always be complete. The command SHALL open no model and run no
indexing.

#### Scenario: The full text tree

- **WHEN** `idxr contents` runs without `--depth`
- **THEN** it prints every folder, file, and section

#### Scenario: A bounded text tree

- **WHEN** `idxr contents --depth 1` runs
- **THEN** it prints the root entries and no children

#### Scenario: A folder or a positional argument

- **WHEN** `--folder` or a positional argument is given
- **THEN** the status is 2, no tree is printed, the text form writes the usage
  error to standard error, and the JSON form writes one failure document

#### Scenario: The folder variable

- **WHEN** `IDXR_FOLDER` names a folder
- **THEN** it is ignored and the workspace's outline is printed

#### Scenario: The workspace is selected

- **WHEN** `--workspace work` runs
- **THEN** the outline is of that workspace's index and the active workspace is
  unchanged

#### Scenario: A bad depth

- **WHEN** `--depth` is not a positive number
- **THEN** the status is 2, no tree is printed, the text form writes the usage
  error to standard error, and the JSON form writes one failure document

#### Scenario: Depth with JSON

- **WHEN** `--depth` is given with `--json`
- **THEN** the status is 2 and one failure document is written

#### Scenario: No index

- **WHEN** the workspace has no index
- **THEN** it exits 1 and names `idxr index`

#### Scenario: An older index

- **WHEN** the index is of an older schema
- **THEN** it exits 1 and names `idxr index`, which upgrades it

#### Scenario: No workspace

- **WHEN** the configuration holds no workspace
- **THEN** it exits 1 and names the setup screen

#### Scenario: An unknown workspace

- **WHEN** `--workspace` names a workspace that does not exist
- **THEN** it exits 1 and names `idxr workspace list`

### Requirement: The contents JSON document

With `--json`, the command SHALL write one document with `version`, `command`
(`contents`), `ok`, `workspace`, `folder`, `nodes`, and `error`. A node SHALL
carry `type` (`folder`, `file`, or `section`) and `name`; a folder or file SHALL
carry `path` and `children`; a file SHALL carry `kind`, `status`, and `pages`; a
section SHALL carry `file`, `heading`, `first_line`, `last_line`, and `page`; a
folder SHALL carry `files` and `sections`. A failure SHALL still write a
document with `error` set.

#### Scenario: The document

- **WHEN** `idxr contents --json` runs
- **THEN** standard output holds one document with the shared keys and a
  complete `nodes` tree

#### Scenario: A folder node

- **WHEN** a folder holds files and sections
- **THEN** its node carries its path, its children, and its file and section
  counts

#### Scenario: A file and a section

- **WHEN** a Markdown file has sections
- **THEN** its node carries its kind, status, pages, and section children, and
  each section carries its file, heading, and locators

#### Scenario: A failure

- **WHEN** the command fails with `--json`
- **THEN** the document carries `error` and the status is not 0

#### Scenario: A usage failure

- **WHEN** a flag is refused with `--json`
- **THEN** one document with `error` set is written and the status is 2

### Requirement: Only the index is read

The outline query, the contents screen, and the contents command SHALL only
read the index. They SHALL write no file, open no model, and send nothing. A
missing or unreadable index SHALL be reported with the next step. A pending
write-ahead log or an older supported schema SHALL be reported, not repaired,
and the command SHALL name `idxr index`.

#### Scenario: Nothing is written

- **WHEN** the contents screen or command runs
- **THEN** no file in the workspace or index directory is changed

#### Scenario: No model is opened

- **WHEN** the contents command runs on a workspace with a remote model
- **THEN** no request leaves the machine, and an unconfirmed egress setting does
  not stop it

#### Scenario: A damaged index

- **WHEN** the index cannot be read
- **THEN** the command exits 1 and names the problem and the next step

#### Scenario: An older index

- **WHEN** the index is of an older supported schema
- **THEN** the command exits 1, names the schema and `idxr index`, and writes
  nothing

#### Scenario: A pending write-ahead log

- **WHEN** another run has left a write-ahead log with changes
- **THEN** the command exits 1, says the log is pending, and writes nothing
