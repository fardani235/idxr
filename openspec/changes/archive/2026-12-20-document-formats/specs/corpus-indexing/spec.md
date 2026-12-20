# Spec Delta

## MODIFIED Requirements

### Requirement: Source discovery

The tool SHALL index one folder chosen by the user. It SHALL include files
whose extension is `.md`, `.markdown`, `.pdf`, `.txt`, `.html`, `.docx`, or
`.epub`, with source kinds `markdown`, `pdf`, `text`, `html`, `docx`, and
`epub` respectively. It SHALL skip hidden entries, directories named `.git`,
and files with any other extension. Skipping an unsupported file SHALL NOT be
reported as an error.

#### Scenario: Only supported files are indexed

- **WHEN** the folder contains `a.md`, `b.pdf`, `c.txt`, `d.html`, `e.docx`,
  `f.epub`, an unsupported file, and `.hidden.md`
- **THEN** the supported files are indexed with their kinds and the others are
  not

#### Scenario: Unsupported files do not fail the run

- **WHEN** the folder contains more files with unsupported extensions than
  supported ones
- **THEN** indexing completes with a success status and no failure entries

### Requirement: Each passage names its section

Every stored passage SHALL name the section it came from. A Markdown section
SHALL be one heading's text, an HTML section one heading's text, a PDF page
one section, a DOCX paragraph one section, an EPUB chapter one section, and a
text file one section. The index SHALL store each section's heading path, line,
paragraph, chapter, or page range, and character range. The text of a section
SHALL be reconstructable from its passages.

#### Scenario: An earlier index is upgraded in place

- **WHEN** an index of schema version 3 is opened by a run that may write
- **THEN** its files, passages, and vectors are unchanged, and every passage
  names a section

#### Scenario: A new file is indexed

- **WHEN** a Markdown file with headings, an HTML file with headings, a PDF
  with pages, a DOCX with paragraphs, an EPUB with chapters, or a text file is
  indexed
- **THEN** each passage names its heading, page, paragraph, chapter, or
  document section and records that section's locator

#### Scenario: A section is read back

- **WHEN** the text of a section is requested
- **THEN** it is the text of its passages in order, with the overlap between
  adjacent passages counted once

### Requirement: Chunking follows document structure

The tool SHALL split Markdown and HTML text at heading boundaries, PDF text
at page boundaries, DOCX text at paragraph boundaries, EPUB text at chapter
boundaries, and text files at one document boundary. A chunk that exceeds the
configured maximum size SHALL be divided with a configured overlap between
adjacent parts. No chunk SHALL combine text from two different PDF pages,
EPUB chapters, DOCX paragraphs, HTML headings, or Markdown sections.

#### Scenario: Large section is split with overlap

- **WHEN** one Markdown, HTML, DOCX, or EPUB unit is longer than the configured
  maximum chunk size
- **THEN** it produces several chunks, adjacent chunks share the configured
  overlap, and every chunk stays inside that unit

#### Scenario: A chunk never crosses a document boundary

- **WHEN** adjacent pages, chapters, paragraphs, or heading sections are
  short enough to fit together
- **THEN** each passage still belongs to one boundary unit and names that unit

### Requirement: Every chunk carries an exact locator

Each chunk SHALL record the absolute file path and a format locator: line
numbers for Markdown, text, and canonical HTML text; page number and character
range for PDF; heading path and character range for HTML; paragraph number and
character range for DOCX; chapter number and character range for EPUB. The
locator SHALL be sufficient to display the identical chunk text from the
source file, or from cached OCR page text for an OCR page.

#### Scenario: Markdown locator round-trips

- **WHEN** a chunk records lines 14 to 38 of a file
- **THEN** reading those lines from the file reproduces the stored chunk text

#### Scenario: Text and HTML locators round-trip

- **WHEN** a chunk comes from text or HTML
- **THEN** re-extracting that format reproduces the stored chunk text at its
  line range or heading path and character range

#### Scenario: Paragraph and chapter locators round-trip

- **WHEN** a chunk comes from DOCX or EPUB
- **THEN** re-extracting that format reproduces the stored chunk text at its
  paragraph number or chapter number and character range

#### Scenario: An OCR page locator round-trips

- **WHEN** a chunk records a page number and character range of OCR text
- **THEN** reading that range of the cached OCR page text reproduces the stored
  chunk text at the recorded page number

### Requirement: A question can be filtered

Seven filters SHALL be recognised outside quoted phrases: `folder:` a path
prefix, `file:` an exact relative path, `kind:` one of `markdown`, `md`, `pdf`,
`text`, `txt`, `html`, `docx`, or `epub`, `heading:` part of the heading path,
`section:` a whole heading path, and `after:`/`before:` a `YYYY-MM-DD` date.
Repeated values are alternatives; latest `after` and earliest `before` are
bounds; fields combine. The filter SHALL be removed before retrieval and
generation.

#### Scenario: A folder narrows the question

- **WHEN** a question carries `folder:projects/alpha`
- **THEN** only passages whose path is that folder or below it are searched

#### Scenario: A file narrows the question

- **WHEN** a question carries `file:projects/alpha/plan.md`
- **THEN** only passages of that file are searched

#### Scenario: A file path is exact

- **WHEN** the file filter is `projects/alpha/plan` without the extension
- **THEN** no file matches and no passage is returned

#### Scenario: A file path keeps its case

- **WHEN** the file filter is `Notes/Plan.md` and the stored path is
  `notes/plan.md`
- **THEN** it is another path and no passage is returned

#### Scenario: A short kind is the same as the long one

- **WHEN** the question carries `kind:md`
- **THEN** Markdown passages are searched, and the document reports
  `markdown`

#### Scenario: Repeated dates are bounds

- **WHEN** the question carries two `after` values out of order, or two
  `before` values
- **THEN** the later `after` and the earlier `before` are the bounds

#### Scenario: A quoted value may hold a space

- **WHEN** the question carries `folder:"My Notes"` or `file:"My Notes/plan.md"`
- **THEN** that value is used and the quotes are not part of it

#### Scenario: A filter inside a phrase is text

- **WHEN** `"folder:notes"` is quoted as a phrase
- **THEN** it is searched as a phrase, not applied as a filter

#### Scenario: Repeated values are alternatives

- **WHEN** the question carries `kind:md kind:pdf`
- **THEN** passages of either kind are searched

#### Scenario: Repeated folders and headings are alternatives

- **WHEN** the question carries two `folder` values or two `heading` values
- **THEN** a passage matching either value is searched

#### Scenario: Repeated file values are alternatives

- **WHEN** the question carries two `file` values
- **THEN** passages of either file are searched

#### Scenario: Repeated section values are alternatives

- **WHEN** the question carries two `section` values
- **THEN** passages of either section are searched

#### Scenario: A section narrows to one section

- **WHEN** a file holds `Pricing`, `Pricing / Decision`, `Pricing / Decision
  notes`, and `Pricing / Decision / Budget`, and the question carries
  `file:notes/plan.md section:"Pricing / Decision"`
- **THEN** only passages whose heading path is exactly `Pricing / Decision` are
  searched

#### Scenario: The empty section

- **WHEN** the question carries `section:""`
- **THEN** only passages before a file's first heading are searched

#### Scenario: A file and a heading combine

- **WHEN** the question carries `file:notes/plan.md heading:"Pricing"`
- **THEN** only that file's passages under a heading path holding `Pricing` are
  searched

#### Scenario: An inverted date range is refused

- **WHEN** the latest `after` is later than the earliest `before`
- **THEN** the question is refused, and the message names the range

#### Scenario: A date range uses the modification time

- **WHEN** the question carries `after:2026-01-01 before:2026-02-01`
- **THEN** only passages whose file changed in that range are searched

#### Scenario: An invalid filter is refused

- **WHEN** a date is not `YYYY-MM-DD` or a kind is not one of the accepted
  kinds
- **THEN** the question is refused before any search, and the message names
  the filter and accepted kinds

#### Scenario: Filters alone are not a question

- **WHEN** the question holds filters and no other word
- **THEN** it is refused, and the message asks for a question

#### Scenario: Text alias maps to text

- **WHEN** the question carries `kind:txt`
- **THEN** text passages are searched and the document reports `text`

#### Scenario: New kinds narrow a question

- **WHEN** the question carries `kind:html`, `kind:docx`, or `kind:epub`
- **THEN** only passages from files of that kind are searched


