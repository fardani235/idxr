# ocr-scanned-pdfs Specification

## Purpose

Makes scanned and image-only PDF pages searchable and citable by recognizing
their text with external OCR tools while keeping the source file unchanged.

## Requirements

### Requirement: OCR fills pages without a text layer

For a PDF page whose extracted text has fewer than the configured minimum
non-space characters, indexing SHALL render that page and recognize it with
OCR when the OCR tools are available, and SHALL use that text at the same page
number for chunking and citation. A page with enough text SHALL NOT be sent to
OCR. A PDF that needed OCR while the tools were missing SHALL be retried when
the tools are available on a later run.

#### Scenario: A scanned PDF becomes searchable

- **WHEN** a PDF has only image pages with no text layer and the OCR tools are
  available
- **THEN** OCR recognizes each page, the chunks carry their page numbers, and
  a word in the recognized text returns the PDF as a citation

#### Scenario: A mixed PDF

- **WHEN** one PDF page has a text layer and another page holds only an image
- **THEN** the text page is not sent to OCR, the image page is recognized, and
  both pages are searchable at their own page numbers

#### Scenario: OCR tools are missing

- **WHEN** `tesseract` or `pdftoppm` is not installed and a PDF page has no
  usable text layer
- **THEN** the page is not sent to OCR and the file keeps its no-text status
  and reason

#### Scenario: The tools are installed later

- **WHEN** a PDF was left without text because the OCR tools were missing and
  a later indexing run has the tools available
- **THEN** the PDF is read again without editing it and its OCR pages become
  searchable

### Requirement: OCR processes are bounded

OCR SHALL render one page and recognize it with fixed arguments through
standard input and output, without a PDF path on a command line or a temporary
file in the indexed folder. Each OCR run SHALL have a fixed timeout and output
cap, a memory limit on Linux, and share the concurrent PDF extraction bound;
timeout or cancellation SHALL stop both processes and leave the index usable.

#### Scenario: OCR times out

- **WHEN** an OCR program does not finish within the timeout
- **THEN** the page is reported as an OCR failure, the processes are stopped,
  and the rest of the run continues

#### Scenario: OCR output is too large

- **WHEN** an OCR program writes more than the output cap
- **THEN** the page is reported as an OCR failure and the processes are stopped

#### Scenario: OCR is cancelled

- **WHEN** indexing is interrupted while an OCR page is being recognized
- **THEN** both OCR processes stop, the unfinished file produces no partial
  chunks, and the previous index remains usable

#### Scenario: OCR stays within the PDF bound

- **WHEN** many PDFs need OCR in one run
- **THEN** the number of OCR pipelines and `pdftotext` runs together stays
  within the fixed PDF extraction bound

#### Scenario: Arguments are fixed and nothing is written

- **WHEN** an OCR page is recognized
- **THEN** the PDF arrives on standard input, no file name is on a command
  line, and no temporary file is created in the indexed folder

### Requirement: OCR text is bounded per file

The total text of all page strings held for one PDF, including both text-layer
page text and cached or newly recognized OCR text, SHALL be at most 64 MiB.
Once adding a page's OCR text would exceed that budget, OCR SHALL NOT run or
be accepted for that page or later OCR pages, and those pages SHALL be
reported as unusable.

#### Scenario: A PDF reaches the OCR text budget

- **WHEN** the text-layer and OCR pages of a PDF would together exceed 64 MiB
  of page text
- **THEN** pages within the budget are processed, remaining OCR pages are not
  run and are reported unusable, the run completes, and the file's held text
  stays within the budget

#### Scenario: Cached OCR text counts toward the budget

- **WHEN** re-reading a PDF would load cached OCR page text over the 64 MiB
  page-text budget together with its other pages
- **THEN** OCR pages that would exceed the budget are not accepted and are
  reported unusable

### Requirement: OCR confidence and per-page problems

Each OCR page SHALL carry a confidence derived from its recognized word
confidences. A page with confidence below 60, a failed OCR run, or OCR text
below the minimum text length SHALL produce no chunks, SHALL be reported as a
problem naming the page and reason without quoting its text, and SHALL never be
cited; other usable pages of the same file SHALL still be indexed.

#### Scenario: A low-confidence page

- **WHEN** an OCR page is recognized with confidence below 60
- **THEN** it produces no chunks, its page number and reason are reported, and
  its text cannot be returned as a citation

#### Scenario: One page fails

- **WHEN** one page of a PDF fails OCR and another page succeeds above the
  confidence threshold
- **THEN** the successful page is indexed and the failure is reported with its
  page number while the run completes

#### Scenario: Every page is unusable

- **WHEN** every page of a PDF fails OCR, is below the confidence threshold, or
  holds too little recognized text
- **THEN** the file keeps the `no_text` status with the no-text reason, has no
  chunks, and cannot be cited

### Requirement: OCR results are cached in the index

The index SHALL cache each recognized OCR page's text and confidence keyed by
the file content hash and page number, and SHALL record the OCR engine
identity. Re-reading the same content SHALL reuse cached pages without running
OCR again; changed content SHALL NOT reuse old pages, and rows whose content
hash no current indexed PDF file holds SHALL be removed after the file writes
complete.

#### Scenario: The same content is read again

- **WHEN** a PDF with OCR pages is read again with the same content hash
- **THEN** the cached recognized text and confidence are used and the OCR
  program is not run for those pages

#### Scenario: The OCR engine changes

- **WHEN** the recorded OCR engine or its identity differs from the current
  one
- **THEN** cached text from the old engine is not used for a new OCR run

#### Scenario: The file content changes

- **WHEN** a PDF's content changes and the index reads its new pages
- **THEN** OCR results for the old content are not reused, and cache rows for
  content no longer in the index are removed

### Requirement: The OCR cache does not force a rebuild

An older index SHALL be carried forward by a non-destructive schema migration
that adds the OCR cache and keeps the stored files, passages, vectors,
full-text rows, and egress confirmation. The cache SHALL start empty, and a
PDF with no text in an upgraded index SHALL be eligible for OCR on the next
run when the tools are available.

#### Scenario: An older index is upgraded

- **WHEN** an index of the previous schema version is opened by a run that may
  write the index
- **THEN** the OCR cache table and file OCR state are added, the stored
  passages, vectors, and confirmation are unchanged, and the cache is empty

#### Scenario: A scanned PDF in an old index

- **WHEN** an upgraded index holds a PDF previously left as `no_text` and the
  OCR tools are available on the next run
- **THEN** that PDF is read again and its OCR pages become searchable without
  re-embedding unchanged passages of other files

### Requirement: OCR pages open from cached text

A citation or contents entry for an OCR page whose file content hash matches
the index SHALL display the cached OCR page text and mark the cited character
range without running OCR again. A changed file SHALL keep the existing
stale-citation behavior.

#### Scenario: A citation opens an OCR page

- **WHEN** the user opens a citation that points to an OCR page and the file
  hash matches the index
- **THEN** the source view shows the cached OCR page text with the cited
  passage marked and starts no OCR process

#### Scenario: A contents entry opens an OCR page

- **WHEN** the user opens a PDF from the contents screen and page 1 has cached
  OCR text
- **THEN** the source view shows that cached page 1 text without starting an
  OCR process

#### Scenario: A stored citation opens an OCR page

- **WHEN** the user opens a stored conversation citation for an OCR page whose
  current file hash matches a cached OCR page
- **THEN** the source view shows that cached page text without starting an OCR
  process

#### Scenario: The PDF changed

- **WHEN** the file hash no longer matches an OCR citation's recorded hash
- **THEN** the existing changed-file behavior shows the indexed passage with a
  stale notice and offers the current page text as it can be read

### Requirement: OCR progress and reporting

While OCR pages are being processed, indexing progress SHALL report page
progress with the file path and page count and SHALL remain interruptible.
Per-page failures and low-confidence pages SHALL appear in the file's indexing
summary problem reason and in text reporting.

#### Scenario: OCR progress is reported

- **WHEN** indexing processes OCR pages for a PDF
- **THEN** progress carries OCR page progress and the file path, and `--quiet`
  suppresses those progress lines

#### Scenario: An OCR page problem is in the summary

- **WHEN** a PDF page fails OCR or falls below the confidence threshold
- **THEN** the summary problems include that file with the page number and
  reason, and the text report shows it
