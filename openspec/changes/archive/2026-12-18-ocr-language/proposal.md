# Proposal

## Why

OCR currently recognizes every scanned PDF page with the fixed English model
(`eng`). A machine that installs another tesseract language, such as
Indonesian (`ind`), cannot use it without editing code, and a scanned PDF in
that language is recognized poorly or not usefully.

## What Changes

- Add an optional `ocr.language` configuration setting, defaulting to `eng`.
  It accepts one or more tesseract language names separated by `+`, such as
  `ind` or `ind+eng`, including slash-named script packs such as
  `script/Latin`, with a bounded syntax; invalid values are refused naming
  `ocr.language` with a single-line bounded error.
- Set the language with `idxr config set --ocr-language` or
  `IDXR_OCR_LANGUAGE`, or edit the optional `ocr` object in the configuration
  file. An empty or whitespace-only `--ocr-language` clears the section to the
  default.
- Show the effective language on the `config` command's `ocr` row with a
  `(default)` marker when the effective setting has no language, and carry the
  `ocr` object in the configuration JSON document when the effective
  configuration has a non-null section.
- Pass the configured language as the single `-l` argument to tesseract and
  include it in the OCR engine identity, so a different language does not
  reuse cached text from another language.
- On the next indexing run, if OCR tools are available and the configured
  language differs from the language last applied to the index, re-read PDFs
  whose OCR is done or incomplete and recognize their OCR pages with the new
  language. PDFs whose OCR state is `none` (no page needs OCR), Markdown files,
  and other unchanged files are not re-read. Text-layer pages of a re-read PDF
  are not sent to OCR again, though the file is rewritten and its passages,
  including text-layer passages, are re-embedded. Old-language cache rows for
  that content are removed in the file write, new rows replace them, and an
  interrupted run leaves the index usable and retries safely.
- Update the `corpus-indexing` incremental-update rule for the OCR-language
  retry, and update README, configuration help, tests, and examples,
  including optional language packs (`tesseract-ocr-ind` and similar).

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `ocr-scanned-pdfs`: the OCR language is configurable, becomes part of the
  OCR invocation and engine identity, and a language change causes eligible
  OCR pages to be recognized again.
- `configuration`: the optional `ocr.language` setting is validated, set by
  flag, environment variable, or file, shown by `config`, kept by `config
  set`, and omitted from JSON when absent.
- `corpus-indexing`: the incremental-update rule permits re-reading an
  unchanged PDF when its OCR language changes.

## Impact

- `internal/config`: optional `ocr` object, language validation, effective
  language getter, overlay flag/environment, and config save clearing/merge
  behavior.
- `cmd/idxr`: `--ocr-language` flag and help text, `config` text row and JSON
  document, bounded display of invalid values, and preservation through
  `config set`.
- `internal/extract`: `OCRExtractor.Language` feeds the fixed `-l` argument and
  existing engine identity.
- `internal/index`: effective language resolution, an index meta value, and
  language-change retries with cache-row replacement without changing the
  schema or configuration version.
- `internal/session`, command wiring, tests, and README updates.
