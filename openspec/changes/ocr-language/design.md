# Design

## Context

See `proposal.md` for the motivation and the specs for the required behavior.

Current OCR uses `defaultOCRParams` in `internal/extract/ocr.go` with
`Lang: "eng"`, builds fixed renderer and recognizer argument lists, and records
the engine identity `dpi=300;raster=png;tesseract=...;lang=eng;psm=6;fmt=tsv`
with each cached OCR page. The config already has optional file-only sections
(`chunking`, `tui`, `redaction`) and normal overlay settings with flags and
environment variables. `Config.Normalize` validates all settings; `Save`
keeps unknown keys; `config` prints effective rows and a JSON document; the
configuration file stays at version 2 when a new key has a default. The
existing `corpus-indexing` "Incremental update" rule skips unchanged files,
with OCR retry exceptions in the indexer; this change adds its language
exception to that spec.

## Goals / Non-Goals

**Goals:**

- Make the OCR language configurable, default `eng`, with a clear syntax and
  validation under `ocr.language`.
- Support file editing, `IDXR_OCR_LANGUAGE`, `--ocr-language`, `config set`,
  and `config` display/JSON output consistently with other settings.
- Pass the language as the single `-l` argument and include it in the engine
  identity, so cached pages from another language are not reused.
- Re-run OCR for PDFs whose OCR was done or incomplete when the configured
  language changes, while leaving text-layer-only PDFs and other unchanged
  files alone.
- Keep the existing OCR engine, cache schema, confidence rules, progress,
  bounds, and doctor tool checks unchanged.
- Keep the configuration version at 2 and the index schema at 5.

**Non-Goals:**

- Detecting the PDF language automatically or selecting multiple language
  packs per page.
- Installing language packs or making `doctor` inspect `tessdata` contents.
- Per-workspace OCR language settings; the configuration remains global.
- Changing OCR DPI, page segmentation mode, confidence threshold, or the
  `eng` default for existing users.
- Adding a new OCR engine or changing the cache table's primary key.
- Avoiding re-embedding unchanged text-layer passages of a mixed PDF that is
  rewritten for a language change.

## Decisions

### D1. Configuration shape, validation, and save behavior

Add an optional pointer section to `config.Config`:

```go
OCR *OCR `json:"ocr,omitempty"`
type OCR struct {
    Language string `json:"language"`
}
```

Absent, null, `{}`, and `{"language":""}` all read as the effective default
`eng`. Add `Config.OCRLanguage() string`, returning `eng` when `OCR` is nil or
its language is empty. `Normalize` validates a non-empty language: one to
eight `+`-separated names, each 1 to 32 bytes of ASCII letters, digits,
underscores, dashes, or slashes, starting with a letter or digit, with no
leading, trailing, or doubled slash, at most 64 bytes total. Slash-named
script packs such as `script/Latin` are accepted. Rejected values produce an
error naming `ocr.language`, with the value made single-line and shortened
before quoting; a raw control character or an unbounded value never reaches
the error or terminal.

`OCR.UnmarshalJSON` will be a strict object decoder, like `Redaction`: a
non-object `ocr` or a non-string `language` (including `null`) produces an
error naming `ocr.language`; keys are read case-insensitively as elsewhere in
the config. `Save` omits an absent/nil `ocr` section by deleting
`merged["ocr"]`, exactly as it deletes `chunking` and `tui`; it does not follow
the `redaction` keep-more pattern. Unknown keys inside an `ocr` section are
preserved on an ordinary save when the section remains present and are lost
only when the section is cleared. `Normalize` leaves explicit empty language
empty so an absent/empty section is not invented, while the getter and
`config` display report `eng (default)`. `CurrentVersion` remains 2 because
the key is new with a default, as other added keys have been.

### D2. Flag and environment overlay

Add `Overrides.OCRLanguage *string`, an overlay field for `ocr.language` with
environment variable `IDXR_OCR_LANGUAGE` and flag `--ocr-language`, and a
`configFlag` entry that allows an empty value. The overlay trims the flag
value like other flags: a non-empty value sets `OCR = &OCR{Language:value}`;
an explicitly empty or whitespace-only flag sets `OCR = nil`, clearing the
section back to the default. An empty or whitespace-only environment variable
is ignored like all other empty environment values. The existing `Apply`
behavior appends the source (`set by --ocr-language` or
`set by IDXR_OCR_LANGUAGE`) to validation errors and `config` lists it under
`overrides`.

Add the flag to `cmd/idxr` config help and the `--ocr-language` row to
`configFlags`; add it to the empty-flag help paragraph. No new command is
added. `config set` starts from the file, so an unrelated `config set` that
gives no OCR flag or variable keeps an existing `ocr` section; the save merge
preserves unknown keys in the section when it stays present.

### D3. Config display and JSON

`config` adds an `ocr` row with `language <effective>` and `(default)` when
the effective configuration has no `ocr` section or an empty language; a
language set by flag or variable is shown without `(default)`. Its JSON
`config` object is the effective configuration: it carries the `ocr` object
with `language` whenever the effective `OCR` section is non-null (including
an empty section with `language: ""`, and any flag/environment overlay), and
omits `ocr` otherwise. The text row uses a bounded single-line display even
for an invalid overlaid value (truncated after sanitizing, like other bounded
output), so an enormous invalid `--ocr-language` cannot flood the terminal.

Invalid file values fail `config.Load`; `idxr config` exits 1 naming
`ocr.language` and the JSON document has `error`, `config: null`, and an empty
`problems` list. Invalid flag/environment values fail in `Apply` and name the
source in the existing overlay wrapper.

### D4. Extractor, effective language, and engine identity

Add exported `DefaultOCRLanguage = "eng"` and `Language string` to
`extract.OCRExtractor`. Add `Indexer.OCRLanguage string` and one effective
language helper used everywhere in an indexing run:

1. `Indexer.OCRLanguage` when non-empty;
2. otherwise `Indexer.OCR.Language` when non-empty;
3. otherwise `extract.DefaultOCRLanguage`.

`prepareOCR` copies `ix.OCR`, sets the copy's `Language` to the effective
language, and prepares that copy; meta comparison uses the same effective
language. `session.Indexer` sets `OCRLanguage` from the session config's
`OCRLanguage()`, alongside the existing OCR extractor field. Direct indexer
tests with only `OCRLanguage`, only `OCR.Language`, or neither all behave
deterministically, with empty resolving to `eng` rather than falsely
triggering a change. `Prepare` sets `params.Lang` from the extractor's
language; the recognizer argument list stays fixed and passes `-l <language>`
as one argument. `ocrParams.identity` already includes `lang=%s`, so a
configured `ind+eng` produces a different identity and misses cached rows
from `eng`.

The existing `session.Options.OCR` / command / indexer seam carries
`Language`; `doctor` continues to report only the OCR programs and versions
and needs no language change. No new process, timeout, memory, or output
option is introduced.

### D5. Re-run OCR when the language changes

The index records the last effective language used for OCR in `MetaOCRLanguage`
(`"ocr_language"`) in the existing `meta` table. It does not change the schema
version or cache primary key. At the start of an indexing run, after preparing
OCR, compare the effective language with the meta value; absent meta is
treated as `eng` (the language every previous build used). If OCR tools are
available and the language differs, set a per-run `ocrLanguageChanged` flag.
Keep the meta value unchanged when tools are unavailable so a later run with
tools can still detect the change.

In the file-read decision, an unchanged PDF with `files.ocr` `done` or
`incomplete` is retried when `ocrLanguageChanged` is true and tools are
available; existing retry rules for `unavailable`, `incomplete`, and
`legacy` remain. Files with `none` (no page needs OCR), Markdown files, and
non-OCR PDFs are not re-read for a language change. A re-read PDF is rewritten
as a whole: its old chunks and their vectors are deleted and every passage is
chunked and re-embedded, including unchanged text-layer passages; only the
pages below `MinPageChars` are sent to OCR again. A mixed PDF therefore costs
OCR for image pages plus embeddings for all its passages, and with remote
embeddings its passages are sent again and recorded in the egress log.

When a PDF is written after OCR processing with tools available, the file
write transaction deletes `ocr_pages` rows for that content hash whose
`engine` differs from the current engine identity before inserting the new
page rows, even when no new page row is produced. A failed or budget-refused
OCR page therefore leaves no old-language cached text for the source view,
and switching back to an earlier language later re-runs OCR rather than
reusing deleted rows. Successful pages write new rows keyed by content hash
and page with the new engine identity, replacing old rows of the same page.

After file writes complete and before embedding, set `ocr_language` to the
effective language when OCR tools are available; this happens even if
embedding later fails, matching the cache-prune lifetime. If the run is
interrupted during file writes, the meta value is not the new language;
already-written files carry new engine rows, and the next run's retry hits
their cache rows without re-running OCR for successful pages, so the
operation is resumable. See A2 under "Decisions made during apply" for what
the meta value holds meanwhile.
The source view does not inspect the language and continues to show cached
page text; a later indexing run replaces or removes it.

A missing language pack is a tesseract program failure: the existing
per-page failure path reports the page number and a sanitized reason, writes
no chunk and no new cache row for that page, and never cites it. Doctor
continues to report the OCR programs and versions; it does not inspect
installed language packs, and the README says to install the needed pack (for
example `tesseract-ocr-ind`).

The `corpus-indexing` delta modifies "Incremental update" to add this
language-change retry exception while keeping its existing scenarios.

## Decisions made during apply

These were decided while implementing, where the design was silent or where
testing against the real programs showed it to be wrong. Each is covered by
tests.

### A1. One validator, in `internal/extract`

The language syntax is `extract.CheckOCRLanguage`, and `config.Normalize`
calls it. `OCRExtractor.Prepare` calls it again and refuses to prepare an
engine for a value it does not accept, so no caller of the extractor, the
configuration included, can put another value on the tesseract command line.
An indexer given such a value directly treats OCR as unavailable for the run,
runs nothing, and leaves the recorded language alone. The syntax admits no
dot, so no name leaves the tesseract data directory, and no `;` or `=`, so
the language cannot forge another field of the engine identity.

### A2. An interrupted change is recorded as mixed

D5 left the old language in `ocr_language` when a change was interrupted.
That loses a change that is then taken back: `eng` to `ind`, interrupted
after some PDFs were rewritten, then back to `eng`, compares `eng` with
`eng`, reads nothing again, and keeps the rewritten PDFs in `ind` for good.
Instead, the transaction that writes the first PDF whose pages the engine
handled in a changed language sets `ocr_language` to the marker `*`, which no
valid language equals. Any later run with the tools then sees a change,
whatever its language, reads the eligible PDFs again, and records its
language when every file is written. A run that stops before it writes such
a PDF leaves the recorded language as it was, so taking that change back
reads nothing.

### A3. A language tesseract could not load is a page failure

With the real tesseract 5.3.4, two things differ from what a fake program
that only exits 1 shows:

- When every configured language is missing, tesseract exits before it reads
  the image, and `pdftoppm` is ended by the broken pipe. The page's reason
  was `pdftoppm failed: signal: broken pipe`. A renderer ended by SIGPIPE
  while the recognizer failed is now reported as the recognizer's failure.
- When one of several languages is missing (`ind+eng` with only `eng`
  installed), tesseract prints `Failed loading language 'ind'`, recognizes
  with the rest, and exits 0. The page would be cached under an identity
  naming a language that was not used, and installing the pack later would
  read nothing again. A `Failed loading language` line on tesseract's error
  output is therefore a page failure whatever the exit status.

The reason is `tesseract failed: the data of the language <name> is not
installed`. The name is taken from that line only when it is one name of the
accepted syntax; otherwise no name is given. Nothing else of the error output
is kept. This replaces the first line of tesseract's output, which held a
path that the 80-byte page reason cut before the language.

### A4. Save writes the section under one key

`Save` removes the section for a cleared language whatever the letter case
of its key in the file, and writes a section that stays present under `ocr`
and `language` only: another spelling the file held is folded into them, with
the keys this build does not know, so no second section or key is left that
would never be read again.

### A5. Left as designed, and worth knowing

- A missing language pack leaves the PDF `incomplete`, and `incomplete` is
  retried by every run, as before this change. With a pack missing, every
  `index`, and every `ask` that updates the index, therefore reads the
  scanned PDFs again, runs both programs per page, and re-embeds the
  passages of mixed PDFs. The README says so. Making a load failure "OCR is
  unavailable" for the run would avoid it, but contradicts the "Language
  data is missing" scenario, which makes it a page failure; it is a
  candidate for a later change.
- `IDXR_OCR_LANGUAGE` for one run is a change of language, and the next run
  without it is a change back; both re-run OCR. The README says so.
- The `config --json` document carries an invalid overlaid value whole,
  JSON-escaped, as it does for every other setting; the text row and the
  error are bounded.
- An unrelated `config set` over a file with `"ocr": {}` writes
  `"ocr": {"language": ""}`: the value is written even when empty (D1), and
  the effective language is unchanged.
- `index` and `ask` write an error as a sentence, so there the setting reads
  `Ocr.language`, as every setting does; `config` writes `ocr.language`.

## Risks / Trade-offs

- **Changing the language re-runs OCR on eligible PDFs and rewrites them** ->
  Only `done`/`incomplete` OCR PDFs are retried, cache rows replace per page,
  and an interrupted run resumes from new cache hits; a large scanned corpus
  can still take substantial OCR time.
- **A re-read mixed PDF re-embeds its text-layer passages too** -> Chunks and
  vectors cascade-delete with the file row; unchanged text pages are not sent
  to OCR, but they are rewritten and embedded again, which costs time and,
  with remote embeddings, sends those passages again and adds egress entries.
  A mixed-PDF test checks OCR runs only for image pages and records the
  embedding count.
- **A missing language pack fails every OCR page** -> The existing per-page
  sanitized failure and problem reason identify the page and tesseract
  failure; old-language cache rows are removed by the file write, and the
  README names installing the pack. Doctor checks the tools, not `tessdata`.
- **Multiple languages are slower and may lower confidence** -> The setting is
  explicit and fixed per run, with the same confidence threshold of 60; users
  choose `ind+eng` only when needed, and the cache identity keeps old results
  from being reused.
- **Configuration shape errors could bypass standard validation** -> A strict
  `UnmarshalJSON` names `ocr.language` for wrong JSON shapes including null
  language, overlays reuse source-qualified validation errors, and display
  bounds invalid values.
- **A language change while tools are unavailable must remain detectable** ->
  Meta is updated only after file writes with tools available; later tool
  installation still triggers the retry for eligible PDFs.

## Migration Plan

No index rebuild and no configuration version migration are required: the new
setting defaults to `eng`, matching every index written before this change;
existing OCR cache rows have `lang=eng` in their engine identity and remain
valid. A new `ocr_language` meta key is written when an indexing run with OCR
tools completes file writes; an absent meta reads as `eng`, so existing
indexes with the default language do not re-read any PDF. Adding `ind` or
another pack is an external installation step.
