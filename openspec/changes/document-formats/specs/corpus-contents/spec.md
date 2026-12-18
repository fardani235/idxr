# Spec Delta

## MODIFIED Requirements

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
