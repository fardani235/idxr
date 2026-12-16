# Proposal

## Why

A scanned PDF, or a PDF page that holds only an image, is reported as `no_text`
and cannot be searched or cited. Many documents arrive as scans, and
`tesseract` is the usual external program for recognizing text when it is
installed. Indexing should turn those pages into ordinary searchable, citable
pages without changing the source file.

## What Changes

- For a PDF page whose extracted text has fewer than the configured minimum
  non-space characters, run OCR when the OCR tools are available. Render only
  that page with `pdftoppm` and recognize it with `tesseract`, using standard
  input and standard output with fixed arguments and no temporary files in the
  indexed folder.
- Keep the page number and character range of OCR text as the page's locator,
  so an OCR page is searched and cited like a page with a text layer. Pages
  that already hold enough text are not OCRed.
- Bound each OCR run by a fixed timeout, an output size limit, and a memory
  limit on Linux. Share the existing concurrent PDF extraction bound, stop
  both processes on timeout or cancellation, and leave the previous index
  usable after an interrupted run.
- Record the confidence of each OCR page. A page whose confidence is below 60,
  whose OCR fails, or whose recognized text is too short is reported as a
  problem naming the page and is never cited. Other pages of the same PDF can
  still be indexed.
- Cache recognized OCR page text and confidence in the index, keyed by file
  content hash and page number with the OCR engine identity recorded, so
  re-reading the same PDF content or retrying an incomplete file does not run
  OCR again. The cache is added by a non-destructive schema migration and rows
  for content no longer in the index are removed.
- Show a cited or contents-opened OCR page from the cached OCR page text when
  the file hash still matches the index. A changed file keeps the existing
  stale-citation behavior.
- Report OCR page progress while indexing and report per-page failures and
  low-confidence pages in the summary. Add an `ocr` check to `doctor` that
  reports `tesseract` and `pdftoppm` when present and warns naming a missing
  binary when absent.
- When the OCR tools are missing, keep the existing no-text behavior; a file
  that needed OCR is retried on a later run when the tools become available.
  No new configuration key is added: OCR runs automatically when the tools are
  installed.

## Capabilities

### New Capabilities

- `ocr-scanned-pdfs`: OCR fallback for PDF pages without enough text, bounded
  OCR processes, confidence and per-page problem reporting, index-cached OCR
  pages, source display from cached OCR text, and OCR progress.

### Modified Capabilities

- `corpus-indexing`: PDF extraction and pages without a text layer include the
  OCR fallback and its failures, and PDF chunk locators include text that came
  from cached OCR.
- `diagnostics`: the doctor report includes an `ocr` check for the OCR tools,
  with a missing tool treated as a warning.

## Impact

- `internal/extract`: a new OCR extractor that finds and runs `pdftoppm` and
  `tesseract`, parses recognized text and confidence, and applies the same
  fixed-argument, bounded-process, and no-temp-file rules as PDF extraction.
- `internal/index`: schema version 5 adds the OCR cache table and a file OCR
  state field through a non-destructive migration; the PDF indexing path runs
  OCR on pages below the minimum, reuses and prunes cached results, and reports
  per-page progress and problems.
- `internal/tui`, `cmd/idxr`, and `internal/session`: source and contents views
  read cached OCR page text for matching file hashes; indexing progress handles
  OCR page events; summary output includes OCR problems.
- `internal/doctor`: an `ocr` check with probes for the two OCR programs,
  version parsing, warning behavior, and README/test updates.
- Tests for OCR extraction with fake programs, TSV text and confidence parsing,
  timeout/output/memory bounds, cancellation, concurrency with PDF slots,
  confidence and failure reporting, cache reuse and pruning, schema upgrade,
  source display, progress, doctor output, and operation without the OCR tools.
- README updates for OCR behavior, its limits, installation, and the doctor
  check. No new Go dependency; `tesseract` and the existing poppler renderer
  remain external tools.
