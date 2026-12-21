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
standard input and output, with the configured OCR language as the single
configurable argument value, without a PDF path on a command line or a
temporary file in the indexed folder. Each OCR run SHALL have a fixed timeout
and output cap, a memory limit on Linux, and share the concurrent PDF
extraction bound; timeout or cancellation SHALL stop both processes and leave
the index usable.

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
- **THEN** the PDF arrives on standard input, the configured language is
  passed as one `-l` argument, no file name is on a command line, and no
  temporary file is created in the indexed folder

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

### Requirement: The OCR language is configured

OCR SHALL use the configured OCR language, defaulting to `eng` when none is
set. The language SHALL be passed to tesseract as one `-l` argument and SHALL
be part of the OCR engine identity. A tesseract failure for missing language
data SHALL use the existing per-page failure reporting.

#### Scenario: Default language

- **WHEN** no OCR language is configured and a scanned page is recognized
- **THEN** tesseract receives `-l eng` and the cached page records an engine
  identity containing `lang=eng`

#### Scenario: A configured language

- **WHEN** `ocr.language` is `ind+eng` and a scanned PDF is indexed
- **THEN** tesseract receives `-l ind+eng` as one argument, the recognized
  text is indexed and cited at its page number, and the cache identity
  contains `lang=ind+eng`

#### Scenario: Language data is missing

- **WHEN** tesseract fails because a configured language is not installed
- **THEN** the page is reported as an OCR failure with its page number and a
  reason that quotes no recognized text, it is never cited, and the run
  completes

#### Scenario: One of several languages is missing

- **WHEN** tesseract reports that it could not load one of the configured
  languages and recognizes the page with the others
- **THEN** the page is reported as an OCR failure naming the language, its
  text is not used or cached, and a later run tries it again

### Requirement: Changing the OCR language re-runs eligible PDFs

Changing the effective OCR language SHALL make the next indexing run with OCR
tools available retry unchanged PDFs whose OCR state is `done` or
`incomplete`; PDFs whose OCR state is `none`, Markdown files, and other files
SHALL NOT be re-read for the language. A re-read PDF SHALL send only pages
below the minimum text length to OCR and SHALL rewrite and re-embed all its
passages. Cache rows of another engine identity for that content hash SHALL be
removed during the file write.

#### Scenario: The language changes

- **WHEN** PDFs whose OCR is done or incomplete were recognized with `eng`,
  `ocr.language` changes to `ind+eng`, and indexing runs with the OCR tools
  available
- **THEN** those PDFs are read again, their OCR pages are recognized with
  `ind+eng`, and their cache rows carry the new engine identity

#### Scenario: Text-only PDFs and other files

- **WHEN** the language changes and a PDF has OCR state `none` or a file is
  Markdown or another unchanged file
- **THEN** that file is not re-read for the language

#### Scenario: A mixed PDF is rewritten and re-embedded

- **WHEN** a mixed PDF with text-layer pages and OCR pages is re-read for a
  language change
- **THEN** only its OCR pages are recognized again, while all its passages are
  rewritten and re-embedded

#### Scenario: The language is unchanged

- **WHEN** the configured language is unchanged, tools are available, and
  files are unchanged
- **THEN** no PDF is re-read or re-recognized because of OCR language

#### Scenario: The tools are missing during a language change

- **WHEN** the language changes while an OCR tool is missing
- **THEN** the language recorded for OCR is not advanced, unchanged files are
  not re-read, and a later run with the tools installed retries eligible PDFs

#### Scenario: A re-read page fails

- **WHEN** a language-change re-read fails to recognize a page
- **THEN** the page produces no chunk, is never cited, and old-language cached
  text for that content hash is removed so the source view does not show it

#### Scenario: An interrupted language change

- **WHEN** indexing is interrupted part way through a language change
- **THEN** files already written use the new language, the previous index
  remains usable, and the next run retries the remaining eligible PDFs while
  reusing cached pages already recognized in the new language

#### Scenario: An interrupted change is taken back

- **WHEN** a language change is interrupted after some PDFs were written in
  the new language, and the next run has the language from before the change
- **THEN** those PDFs are read again and recognized in that language, and no
  page of the abandoned language stays indexed or cached

### Requirement: Workspace OCR language override

A workspace's effective `ocr.language` SHALL be the language used for OCR of
that workspace's PDFs. Changing or removing a workspace OCR override SHALL
make the next indexing run with OCR tools retry unchanged PDFs whose OCR state
is `done` or `incomplete`, while other workspaces keep their language. A
folder-only run SHALL use the global OCR language.

#### Scenario: Workspace OCR language is used

- **WHEN** a workspace sets `ocr.language` to `ind+eng` and indexes a scanned
  PDF
- **THEN** OCR runs with `ind+eng` for that workspace

#### Scenario: Changing a workspace OCR override re-reads that folder

- **WHEN** a workspace OCR language override changes
- **THEN** the next indexing run with OCR tools retries unchanged PDFs whose OCR
  state is `done` or `incomplete` in that workspace's folder

#### Scenario: Removing a workspace OCR override re-reads that folder

- **WHEN** a workspace OCR language override is removed and the global OCR
  language differs from the recorded language
- **THEN** the next indexing run with OCR tools retries unchanged PDFs whose OCR
  state is `done` or `incomplete` in that workspace's folder

#### Scenario: Other workspaces keep their language

- **WHEN** one workspace changes its OCR language override
- **THEN** other workspaces keep their effective OCR language

#### Scenario: Folder-only run uses global OCR language

- **WHEN** a folder-only run indexes a folder that a workspace also names
- **THEN** it uses the global OCR language, and the next workspace run uses the
  workspace override and applies the existing re-OCR rule if the language
  differs
