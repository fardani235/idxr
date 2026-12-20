# document-formats Specification

## Purpose

Makes plain text files, saved HTML pages, Word documents, and EPUB books
searchable and citable beside existing notes, with locators that match each
format's structure.

## Requirements

### Requirement: Text and HTML documents are indexed

The tool SHALL index `.txt` files as source kind `text` and `.html` files as
source kind `html`. Text SHALL be UTF-8 and keep its lines. HTML SHALL honor a
BOM or declared character set, refuse an unknown declared charset as
unreadable, keep valid undeclared UTF-8 as UTF-8, and decode other undeclared
bytes as windows-1252. HTML SHALL use the existing parser, drop scripts,
styles, navigation, forms, hidden nodes, and non-text elements, and derive
heading paths directly from heading elements.

#### Scenario: A plain text file

- **WHEN** a UTF-8 `.txt` file with several lines is indexed
- **THEN** its passages are searchable, keep text in line order, and cite a
  line range in the file

#### Scenario: An HTML page with headings

- **WHEN** an `.html` file holds `<h1>Guide</h1>` and an `<h2>Install</h2>`
  section with paragraph text
- **THEN** the passages record the heading path `Guide / Install`, and a word
  in the section returns that section as a citation

#### Scenario: HTML character sets and noise

- **WHEN** an HTML file declares a legacy charset, omits a declaration while
  holding UTF-8 after the first 1 KiB, or holds script/style/navigation/hidden
  content
- **THEN** the declared or UTF-8 text is decoded, dropped content is absent,
  and a malformed but readable page still yields its text

#### Scenario: Unknown declared charset

- **WHEN** an HTML file declares a charset label that cannot be decoded
- **THEN** the file is reported as unreadable with a reason naming the charset
  problem and no chunks are created

#### Scenario: Markdown-looking HTML text is plain text

- **WHEN** an HTML paragraph begins with `#`, `---`, a fence marker, or a list
  marker
- **THEN** it stays body text in its heading's section and does not create a
  heading, front matter, or code block

### Requirement: Word documents are indexed

DOCX SHALL read body paragraphs from `word/document.xml`, including table
cells, using only `w:t`, with tabs and breaks as spaces; drawings, text boxes,
deleted or moved content, headers, footers, footnotes, and comments SHALL be
ignored. A missing or invalid document part or XML SHALL make the file
unreadable with a bounded reason.

#### Scenario: DOCX paragraphs in order

- **WHEN** a `.docx` file holds several body and table paragraphs, a text box
  in a drawing, and a tracked deletion
- **THEN** passages preserve body and table paragraph order, cite paragraph
  numbers, and contain neither the text box nor the deleted text

#### Scenario: A malformed Word archive

- **WHEN** a `.docx` file lacks `word/document.xml`, is not a valid zip
  archive, or its XML cannot be read
- **THEN** the file is recorded as `unreadable` with a bounded reason naming
  the problem, it produces no chunks, and the run completes

### Requirement: EPUB documents are indexed

EPUB SHALL use the first container rootfile, resolve manifest paths inside the
archive, and read linear non-nav XHTML spine chapters in order; chapter numbers
count those selected spine items. Missing or invalid parts and encrypted text
SHALL be unreadable; obfuscated fonts SHALL be ignored.

#### Scenario: EPUB chapters in spine order

- **WHEN** an `.epub` file has navigation, non-linear, and linear XHTML spine
  items
- **THEN** its passages follow the non-nav linear XHTML chapters in order and
  cite chapter numbers starting at 1

#### Scenario: A malformed EPUB archive

- **WHEN** an `.epub` file lacks its container or package part, is not a valid
  zip archive, or its spine is empty
- **THEN** the file is recorded as `unreadable` with a bounded reason naming
  the problem, it produces no chunks, and the run completes

#### Scenario: EPUB path and encryption checks

- **WHEN** an EPUB manifest path escapes the archive or its encrypted-content
  list marks text as encrypted
- **THEN** the file is refused with a bounded unreadable reason, while a book
  that only obfuscates fonts is still read

### Requirement: Document size limits

Text and HTML input SHALL be at most 16 MiB with HTML decoded text at most
64 MiB plus 1 KiB; DOCX shall be at most 64 MiB and EPUB at most 128 MiB;
canonical text from one file SHALL be at most 32 MiB. One archive SHALL have
at most 10000 entries, a central directory of at most 8 MiB, and at most 32 MiB
cumulative uncompressed XML/HTML; DOCX paragraphs SHALL be at most 100000,
EPUB chapters at most 2000, and HTML nodes and depth at most 200000 and 1000
per document or chapter.

#### Scenario: An oversized file

- **WHEN** a text, HTML, DOCX, or EPUB file exceeds its format size limit
- **THEN** indexing reports that file as too large and continues with the
  other files

#### Scenario: Too many document units

- **WHEN** a DOCX XML holds more than 100000 paragraphs or an EPUB spine holds
  more than 2000 chapters
- **THEN** the file is reported too large and produces no chunks

### Requirement: Archive and parser bounds

Archive entry and central-directory limits SHALL be checked from the byte
slice before the ZIP directory is built; entry, uncompressed, HTML token,
node, and depth bounds SHALL be enforced before memory grows with crafted
input. Extraction output and parser overhead SHALL be charged to the indexing
memory budget. Exceeding a bound SHALL report `too_large` or `unreadable` and
never abort the run or write inside the indexed folder.

#### Scenario: A crafted archive

- **WHEN** a DOCX or EPUB archive declares too many entries, has an oversized
  central directory, expands past the uncompressed limit, or contains deeply
  nested or formatting-heavy HTML
- **THEN** extraction stops within the fixed bounds, the file is reported as
  too large or unreadable, and no file is written in the indexed folder

#### Scenario: The memory budget covers document extraction

- **WHEN** a large document or archive is read alongside other files
- **THEN** its compressed bytes, zip directory, parser/DOM overhead, bounded
  text output, and records are charged to the indexing budget and the run
  stays within the fixed bound

### Requirement: Document chunking uses format locators

Chunking SHALL reuse existing windows and overlap with boundaries per format:
text document, HTML heading, DOCX paragraph, EPUB chapter, and PDF page. No
chunk SHALL cross its boundary. Stored locators SHALL include line range for
text, heading path and character range for HTML, paragraph number and
character range for DOCX, and chapter number and character range for EPUB.
Re-extracting the source at the stored locator SHALL reproduce the passage.

#### Scenario: A long unit splits with overlap

- **WHEN** one text body, HTML heading section, DOCX paragraph, or EPUB chapter
  is larger than the configured chunk size
- **THEN** it produces several overlapping chunks without crossing its format
  boundary, each with its character range

#### Scenario: Each format round-trips its locator

- **WHEN** a chunk comes from text, HTML, DOCX, or EPUB
- **THEN** re-extracting the source using its line, heading and character,
  paragraph and character, or chapter and character locator reproduces the
  stored passage text

### Requirement: Document citation locators

Citation strings SHALL be kind-aware: line range for Markdown and text,
heading path plus character range for HTML, paragraph number plus character
range for DOCX, chapter number plus character range for EPUB, and page for
PDF. Citation rails, `ask` and session JSON, stored citations, and exported
citations SHALL use them; renderers SHALL NOT repeat a heading already named
by the locator and SHALL apply en-dash replacement only to line ranges.

#### Scenario: A new-format citation names its locator

- **WHEN** an answer cites an HTML heading, a DOCX paragraph, or an EPUB chapter
- **THEN** the rail and JSON show the heading path, paragraph, or chapter and
  character range beside the path

#### Scenario: No duplicated heading in an exported citation

- **WHEN** an HTML citation under `Guide / Install` is exported or shown in a
  prompt
- **THEN** the heading path appears once together with its character range,
  and a hyphen inside a heading path is not changed

#### Scenario: A stored or exported citation keeps the locator

- **WHEN** a citation to a new-format file is saved in a conversation or
  exported
- **THEN** its stored or exported reference names the format locator and path

### Requirement: Document source views

Source views SHALL use the same per-kind size limit as indexing, re-extract
canonical text for HTML, DOCX, and EPUB before any UTF-8 check, mark the cited
passage when the hash matches, and keep stale behavior when changed. Stored
citations SHALL open by their stored kind, heading, line, page, or range
fields; the editor SHALL open Markdown and text at their line and HTML, DOCX,
and EPUB at the top without a line argument.

#### Scenario: A DOCX citation opens its paragraph

- **WHEN** the user opens a citation to a DOCX paragraph
- **THEN** the source view shows the file's paragraphs, marks that paragraph,
  and names a paragraph locator

#### Scenario: An EPUB citation opens its chapter

- **WHEN** the user opens a citation to an EPUB chapter
- **THEN** the source view shows that chapter's text, marks the cited passage,
  and names a chapter locator

#### Scenario: An HTML citation shows its heading

- **WHEN** the user opens a citation to an HTML passage under
  `Guide / Install`
- **THEN** the source view shows the canonical HTML text, marks the passage,
  and names the heading path and character range

#### Scenario: A stored citation of a new format

- **WHEN** the user opens a stored citation for a text, HTML, DOCX, or EPUB
  file
- **THEN** the source view re-extracts the current file and opens at the
  stored line, heading, paragraph, or chapter without a stale hash claim

#### Scenario: A large document opens

- **WHEN** a valid DOCX or EPUB is within its format limit but above 16 MiB
- **THEN** its citation opens in the source view with the same kind limit

#### Scenario: A changed document is stale

- **WHEN** a cited text, HTML, DOCX, or EPUB file changed after indexing
- **THEN** the source view says the file changed and offers the current text
  without presenting shifted text as the original citation

#### Scenario: Editing a non-line citation

- **WHEN** the user presses the edit key on an HTML, DOCX, or EPUB citation
- **THEN** the editor opens the file at the top without a paragraph or chapter
  number as a line argument
