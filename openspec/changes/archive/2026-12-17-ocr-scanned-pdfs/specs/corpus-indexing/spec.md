# Spec Delta

## MODIFIED Requirements

### Requirement: PDF extraction

For a PDF file the tool SHALL extract text page by page using the `pdftotext`
program, SHALL use the OCR fallback for a page without enough text when the
OCR tools are available, and SHALL record the page number of every chunk it
produces.

#### Scenario: Page number is preserved

- **WHEN** a PDF has a paragraph on page 12 that matches a query
- **THEN** the returned chunk reports page 12

#### Scenario: Poppler is missing

- **WHEN** `pdftotext` is not available on the system
- **THEN** every PDF file is reported as unreadable, the message names
  `pdftotext`, and Markdown files are still indexed

#### Scenario: An OCR page keeps its page number

- **WHEN** a PDF page without a text layer is recognized by OCR and its text
  matches a query
- **THEN** the returned chunk reports that page number

### Requirement: Pages without a text layer are reported

A page or file that yields fewer than a small configured minimum of text
characters after OCR when the OCR tools are available SHALL be marked as having
no usable text. The tool SHALL report those files in the indexing summary with
the reason, and SHALL NOT create chunks from them.

#### Scenario: Scanned PDF is reported, not cited

- **WHEN** a PDF contains only page images and no text layer, and the OCR tools
  are unavailable or cannot read the page
- **THEN** indexing reports the file as having no text layer and no chunk from
  it can be returned as a citation

#### Scenario: A mixed PDF names the remaining pages

- **WHEN** a PDF has text pages and a page that still has no usable text after
  OCR
- **THEN** indexing reports the pages without text by number and creates no
  chunks from those pages

### Requirement: Every chunk carries an exact locator

Each chunk SHALL record the absolute file path, the character range, and the
first and last line number for Markdown, or the page number and character range
for PDF. The locator SHALL be sufficient to display the identical chunk text
from the source file, or from cached OCR page text in the index when the page
was recognized by OCR.

#### Scenario: Markdown locator round-trips

- **WHEN** a chunk records lines 14 to 38 of a file
- **THEN** reading those lines from the file reproduces the stored chunk text

#### Scenario: An OCR page locator round-trips

- **WHEN** a chunk records a page number and character range of OCR text
- **THEN** reading that range of the cached OCR page text reproduces the stored
  chunk text at the recorded page number

### Requirement: Interruptible indexing with progress

Indexing SHALL report progress as a count of files completed and a total, in
the folder's file order, and SHALL report OCR page progress as supplemental
progress through the same callback without changing file order. An indexing
run SHALL produce the same index as a run that reads the files one at a time.
An interrupted run SHALL leave the previous index usable.

#### Scenario: Interrupted run keeps the old index

- **WHEN** the user cancels indexing after some files are processed
- **THEN** the tool exits its progress view and the previous index still answers
  queries

#### Scenario: Progress follows the folder order

- **WHEN** the files finish reading out of order
- **THEN** the completed count rises in the folder's file order, and it does
  not pass a file that is not written yet

#### Scenario: OCR progress is supplemental

- **WHEN** OCR pages are processed while files are read in parallel
- **THEN** OCR page progress names the file and candidate page count without
  changing the order of completed file counts

#### Scenario: The index matches a sequential run

- **WHEN** the same folder is indexed with several readers and with one
- **THEN** both indexes hold the same files and the same chunk text in the same
  order, and the summary reports the same counts

### Requirement: Indexing memory is bounded

Indexing SHALL bound the memory held by files that are read but not yet
written by a fixed budget, whatever the number and size of the files, and
SHALL bound the number of concurrent PDF extractions and OCR pipelines. The
budget SHALL cover what a file holds while it is read and chunked, not only
its result: apart from a PDF extraction in progress, which the extraction
bound covers, no memory a file holds SHALL grow with its size or its text
beyond what the file is charged.

#### Scenario: Many large PDFs stay within the bounds

- **WHEN** a folder holds more large PDFs than the reader count
- **THEN** the number of files in flight, the number of `pdftotext` runs, and
  the number of OCR pipelines stay within the fixed bounds, and the run
  completes

#### Scenario: A PDF at the OCR text budget

- **WHEN** a PDF's text-layer and OCR pages together reach the 64 MiB
  page-text budget
- **THEN** the file stays within what it is charged, remaining OCR pages are
  reported unusable, and the run completes

#### Scenario: One file larger than the budget

- **WHEN** one file is larger than the byte budget
- **THEN** it is read alone, not refused, and the run completes

#### Scenario: Headings that would repeat into every passage

- **WHEN** a Markdown file within the size and chunk limits holds many small
  sections under long headings, so that their heading paths would hold more
  than the per-file heading limit
- **THEN** indexing refuses the file as too large while it is read, the reason
  names the limit, and no chunk is built for it

#### Scenario: One large section or one large page

- **WHEN** a Markdown file at the size limit is a single section, or a PDF
  yields a single page of text near the output limit
- **THEN** what the file holds while it is chunked stays within what it is
  charged, and its chunks are the same as before

#### Scenario: More code blocks or pages than the limits

- **WHEN** a Markdown file holds more fenced code blocks than the per-file
  limit, or a PDF yields more pages than the per-document limit
- **THEN** indexing refuses the file as too large, the reason names the limit,
  and the run completes with the other files indexed
