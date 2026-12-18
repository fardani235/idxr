# Spec Delta

## MODIFIED Requirements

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

## ADDED Requirements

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
