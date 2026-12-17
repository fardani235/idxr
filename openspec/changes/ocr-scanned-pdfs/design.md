# Design

## Context

See `proposal.md` for the motivation and the specs for the required behavior.

The existing PDF path has the pieces this change builds on:

- `internal/extract/pdf.go` runs `pdftotext` with the PDF on standard input,
  fixed arguments, a timeout, an output cap, a `WaitDelay`, and a Linux
  address-space limit. `FindPdftotext` uses `exec.LookPath`, so a program in
  the indexed folder is never run.
- `internal/index.Indexer.read` gets page strings from `PDF.Pages`, counts
  their letters, and calls `chunk.PDFLimit`. A page below `MinPageChars`
  produces no chunks; a whole file below `MinFileLetters` becomes `no_text`
  with the current "OCR is not supported" reason. The `pdfSlots` semaphore
  bounds concurrent `pdftotext` runs to two.
- `internal/index` is at schema version 4. Non-destructive migrations are
  registered in `internal/index/migrate.go`; an older index keeps its files,
  passages, vectors, full-text rows, and egress confirmation.
- `internal/tui/source.go` displays a PDF citation by reading the file and
  calling `pdf.Page`; `buildSource` already compares the file hash with the
  indexed hash. The contents screen uses the same page-extraction path.
- `internal/doctor` reports `pdftotext` from probes named `FindPdftotext` and
  `PdftotextVersion`. Missing optional tools are warnings, not failures.
- `tesseract` and `pdftoppm` are not present on every machine. The current
  tests run without `tesseract`; OCR tests must use fake programs and must not
  require either OCR binary to be installed.

There is no configuration setting for OCR today and no dependency on a Go OCR
library.

## Goals / Non-Goals

**Goals:**

- Make scanned and image-only PDF pages searchable and citable with the same
  page-number and character-range locators as text-layer pages.
- Run OCR only for pages below the configured minimum text length, and only
  when both OCR programs are available.
- Keep OCR processes bounded in time, output, memory, and concurrency, and
  stop every process on timeout or cancellation.
- Cache recognized text and confidence in the index without rebuilding stored
  passages or vectors.
- Report OCR progress, per-page failures, and low-confidence pages clearly,
  without putting recognized text in a reason or error.
- Show cached OCR page text when opening a citation or contents entry whose
  file hash still matches the index.
- Report missing OCR tools in `doctor` as a warning naming the missing binary.
- Keep behavior unchanged when OCR tools are not installed.

**Non-Goals:**

- Replacing `pdftotext` for pages that have a text layer.
- OCR of Markdown files, standalone images, or pages that already have enough
  text.
- An OCR language setting, page segmentation mode setting, rotation or
  deskew setting, or configurable confidence threshold. The defaults are fixed
  and documented.
- Bounding boxes, word coordinates, or sub-page citations. OCR text is a
  page's text with the same character-range locator as text-layer pages.
- Guaranteeing handwriting, rotated scans, non-English scans, or low-quality
  images; OCR is best effort, and low-confidence output is refused.
- Running OCR during setup, source viewing, `doctor`, or `contents`; OCR runs
  during indexing, and source viewing reads the cache.
- A new Go dependency, a network service, or a background OCR daemon.
- Scanning the indexed folder itself, or leaving temporary files inside it.

## Decisions

### D1. When OCR runs

After `pdftotext` returns pages, each page with fewer than `MinPageChars`
non-space characters is an OCR candidate. This covers a fully scanned PDF and
an image-only page inside a mixed PDF with one rule. Pages with enough text
are never OCRed. OCR runs automatically whenever both `pdftoppm` and
`tesseract` are found through `exec.LookPath`; no configuration key is added.

When either tool is missing, the page keeps the current no-text behavior and
no OCR process is started. The no-text reason is updated to name the missing
OCR tool or to say OCR was unavailable instead of claiming OCR is not
supported, while keeping the existing "no text layer" wording that tests and
readers already use. A PDF whose pages needed OCR while a tool was missing is
retried on a later run when the tool is available, without editing the PDF.

Alternative considered: OCR every PDF page unconditionally. That wastes time on
pages with a text layer and can replace good `pdftotext` text with worse OCR
output, so OCR is only a fallback for pages below the existing minimum.

### D2. OCR runner and process bounds

A new `extract.OCRExtractor` in `internal/extract/ocr.go` owns both programs.
Its zero value looks the programs up on `PATH` once per indexing run; its
fields allow a test to supply fake programs, timeouts, and output limits. It
uses fixed arguments:

- `pdftoppm -r 300 -f N -l N -png -singlefile -` renders only page N from the
  PDF on standard input and writes one PNG to standard output. `N` is an
  integer page number, never a file name, and the single `-` argument means
  standard input and standard output, not a file name in the current folder.
- `tesseract stdin stdout -l eng --psm 6 tsv` recognizes the PNG stream from
  standard input and writes Tab-Separated Values (TSV) to standard output.
  The recognized page text is reconstructed from word rows: words are joined
  by spaces within a line, and lines are separated by line breaks in their
  output order.

Both commands run with fixed environments, no shell, stderr bounded to a small
first-line buffer, and no temporary files. The renderer's stdout is piped to
the OCR process's stdin as a stream, so the image is not stored in memory as a
single buffer. The PDF itself goes to the renderer through a bytes reader.
The page number is the only per-page value given to either command.

The OCR constants are fixed, with test hooks where the existing PDF tests use
them:

- `DefaultOCRTimeout`: 60 seconds per page;
- `DefaultOCRMaxTSV`: 4 MiB of TSV output per page;
- `DefaultOCRMaxText`: 4 MiB of cleaned text per page;
- `OCRFileTextMax`: 64 MiB of page text across text-layer and OCR pages of one
  PDF, charged by the existing PDF output budget in `readCost`;
- `OCRMemoryLimit`: 2 GiB of address space per process on Linux, best effort;
- `OCRMinConfidence`: 60 on the 0-to-100 Tesseract confidence scale;
- `OCRVersionTimeout`: 5 seconds for one bounded version probe.

The extractor also determines the OCR engine identity once per indexing run.
It runs `tesseract --version` with fixed arguments, a fixed environment, a
4 KiB output cap, the version timeout, and a restricted parser that accepts a
line of the form `tesseract <version>` where the version uses only
`[0-9][0-9A-Za-z.+~-]{0,31}`. The identity is a single fixed ASCII string that
records the renderer DPI, renderer image format, tesseract version (or
`unknown` when the probe fails or reports no version), language, page
segmentation mode, and output format, for example
`dpi=300;raster=png;tesseract=5.3.0;lang=eng;psm=6;fmt=tsv`. Changing any
constant in that list therefore changes the identity and misses old cache
rows. The probe never quotes arbitrary program output, and a failed probe is
not an error for OCR; it uses `unknown` and still recognizes pages.

On Linux both processes receive an address-space limit before they run, using
the existing per-system memory-limit files, parameterized so the PDF limit and
the OCR limit can differ. On other systems the timeout and output caps still
apply. Each process is context-bound and waited for, with a short `WaitDelay`;
on Unix the two processes are placed in one process group and the group is
killed on timeout, output overflow, or cancellation so a stalled renderer
cannot keep the OCR process's pipe open. On all systems the runner closes
pipes and waits for both children before returning. A timeout, overflow,
non-zero exit, unreadable output, or cancellation becomes a sanitized page
error with the program name and a bounded first line of stderr; no PDF path,
recognized text, or unbounded stderr is put in the error. A valid TSV stream
with a header and zero word rows is an empty recognized page with confidence
0, not a failure; missing, unreadable, or headerless output is a process
failure.

OCR uses the existing `pdfSlots` semaphore: each OCR page pipeline acquires a
slot and releases it when both processes have exited, so concurrent
`pdftotext` runs and OCR pipelines together never exceed the existing fixed
bound. The existing memory budget charges a PDF once, not once per OCR process;
the process memory limit is per pipeline, and the slot bound caps their number,
which is the same kind of trade-off as the current `pdftotext` limit.

Alternative considered: invoking a single external program to render and OCR.
That adds another tool dependency and makes its bounds opaque. Running two
known programs through a bounded pipe keeps the existing process-limit pattern
and works with the same poppler installation that supplies `pdftotext`.

### D3. Confidence, page results, and file status

TSV word rows carry a confidence from 0 to 100. The page confidence is the
mean of the confidences of recognized word rows with non-empty text; rows with
negative confidence (non-word layout rows) are ignored. An empty page has
confidence 0. If the OCR process succeeds, its text is cleaned with the same
UTF-8 and NUL rules as `pdftotext`.

A page is usable when its cleaned text has at least `MinPageChars` non-space
characters and its confidence is at least `OCRMinConfidence`. A usable page
replaces the empty page text before `chunk.PDFLimit` runs, so its chunks
record the same page number and character offsets as a text-layer page. A page
that fails the process, has confidence below 60, or has too little recognized
text produces no chunks and is recorded as an unusable page with a per-page
reason naming the page number and either the sanitized process error or the
confidence value. Reasons never quote recognized text.

File status follows the existing rule after OCR:

- If at least one page has usable text, the file is `ok`; any remaining
  unusable pages are listed in the file reason with their page numbers and
  reasons, using the bounded page-number-and-reason format below.
- If no page has usable text, the file is `no_text`, its reason keeps the
  current "no text layer" prefix with the per-page OCR detail or missing-tool
  detail, and it produces no chunks.
- A page that OCR cannot read is never cited. A file with a missing OCR tool
  remains `no_text` and is retried later when the tool appears.

Within one PDF, the total length of all page strings held after OCR (text-layer
pages plus cached or new OCR pages) is bounded by `OCRFileTextMax`, 64 MiB.
The OCR candidate pages are processed in page order against the remaining
budget: every page text already held consumes budget, each cached or new OCR
page is accepted only when its text fits the remaining budget, and once a page
would exceed it, no further OCR process is started and that page and remaining
candidate pages are recorded as unusable with an "OCR text limit reached"
reason. This keeps the text held by the file within the PDF output budget that
`readCost` already charges, so the existing indexing memory bound continues to
hold.

The file reason format is bounded and names both page numbers and reasons. Per
page messages are single-line, sanitized, and truncated to 80 bytes, for
example `page 2: OCR confidence 31 is below 60`, `page 4: tesseract did not
finish within 1m0s`, or `page 5: OCR text limit reached`. The file reason lists
at most eight pages in that form, followed by `and K more` when there are more,
and the final reason is bounded to 512 bytes. A file with no usable pages uses
the `no text layer: ...` prefix with the same bounded detail; a mixed file uses
`N of M pages have no usable text (...)`; a missing tool names the missing
binary. Tests update exact-reason fixtures where the old page-number-only list
was asserted.

The page result is also returned to the indexer as an OCR page record (page
number, cleaned text, confidence, engine identity) even when confidence is
below the threshold, so a low-confidence result is not recomputed on every
re-read. Another result of the same kind is an empty valid TSV page with
confidence 0, which is likewise cached. Process failures have no recognized
text and are not cached.

### D4. OCR cache and schema version 5

The index moves to schema version 5. `baseSchema` and the version 5 migration
add a non-destructive table and column:

```sql
CREATE TABLE ocr_pages(
  content_hash TEXT NOT NULL,
  page         INTEGER NOT NULL,
  engine       TEXT NOT NULL,
  text         TEXT NOT NULL,
  confidence   REAL NOT NULL,
  PRIMARY KEY(content_hash, page)
);
ALTER TABLE files ADD COLUMN ocr TEXT NOT NULL DEFAULT '';
```

`ocr_pages` is keyed by the PDF content hash and 1-based page number, matching
the existing SHA-256 hash recorded in `files.content_hash`; `engine` records
the OCR engine identity string defined in D2. `files.ocr` is the per-file OCR
state:

- `legacy`: set by the version 5 migration on existing PDF rows, meaning the
  file was indexed before OCR state existed;
- `none`: the file was examined and no page needed OCR because every page
  already had enough text;
- `done`: all pages that needed OCR have a cached result, including a cached
  low-confidence or empty valid-TSV result;
- `incomplete`: at least one page's OCR process failed or produced no result;
- `unavailable`: at least one page needs OCR but an OCR tool was missing.

Markdown rows keep `""`; they never use OCR.

The cache is read before running OCR for a candidate page. A hit for the same
content hash, page, and current engine identity is used directly, including a
low-confidence or empty valid-TSV result, so it is reported again without
rerunning tesseract. A miss runs OCR and stores the new page result. A
different recorded engine identity is a miss; the new result replaces the old
row when that page is read again. Writing a file's rows and its `ocr` state
happens in the same transaction as the file `writeFile` transaction; cached
rows reused by the read are not rewritten. Rows are pruned after the file
writes complete and before embedding, still under the write lock and also when
embedding later fails: delete rows whose `content_hash` is not held by any
current PDF row in `files`, preserving a row when another current file shares
the same content hash. A cancelled run that ends before the file writes
complete does not prune.

Retrying unchanged files uses the explicit state without changing the normal
incremental rule:

- An `unreadable` file is still retried, as before.
- A PDF with `unavailable` or `incomplete` OCR state is retried when OCR tools
  are currently available; `unavailable` is not re-read while the tools are
  still missing and `incomplete` is not re-read while they are unavailable.
- A `legacy` PDF with `no_text` status or a "no text layer" reason is retried
  when OCR tools are available so installing OCR repairs an upgraded index; it
  is not re-read while the tools are missing. Legacy text-layer PDFs with no
  no-text layer reason are skipped as before.
- A PDF with `none` or `done` OCR state is not retried solely for OCR. An
  unchanged `done` file is not re-read only because the OCR engine identity
  changed; when it is read again for another reason, the new identity misses
  the old rows.

A non-destructive migration step adds the table and column, then marks existing
PDF rows `ocr = 'legacy'`, and leaves every stored file, passage, vector,
full-text row, and the egress confirmation untouched. Old no-text PDFs become
eligible for OCR when the tools are present. A newer build's index is still
refused, and an older build refuses a version 5 index; rollback requires
removing the index file as with other schema changes.

Alternative considered: storing OCR text in a sidecar file under the state or
cache directory. That would need its own locking, cleanup, and stale rules and
would leave a second privacy copy outside the index; the index already holds
the passages and has a migration and lock story.

### D5. Source display from the cache

All PDF source paths receive the open index store (or a small lookup function
supplied by the caller) in addition to the PDF extractor: `buildSource` for a
normal citation, and `buildPlaceSource` for a stored-conversation citation and
for the contents view. When they open a PDF page, they read the file through
the root as today and compute its SHA-256 hash from those bytes. If a cached
`ocr_pages` row matches that hash and page, they use the cached page text for
the source view and mark the stored character range with the existing
`chunk.SliceChars`/`pdfDoc` logic; no OCR process is started. If no cached row
exists, the existing `pdftotext` page path is used. `buildSource` keeps its
existing hash comparison: a matching hash uses the cached OCR page text, while
a changed file shows the indexed passage as stale and offers the current page
as before. Stored citations have no recorded hash and use the hash of the
currently read bytes to find a cached OCR page; the contents view does the
same because its tree node has no hash. Tests pass a nil lookup where no cache
is involved, preserving current behavior. Call sites in `cmd/idxr`, `tui` chat
and actions, and `tui` contents are updated to pass the store lookup.

### D6. Progress, problems, and outputs

`index.Progress` gains the existing phase vocabulary value `ocr` with `Path`
set to the PDF path and `Done`/`Total` counting OCR candidate pages for that
file: `Done` is the number of candidate pages handled so far, from 1 through
`Total`, not the PDF page number, so non-contiguous pages such as 3 and 100
still produce `Done` 1 of 2 and 2 of 2. The reader sends each OCR page event
over a progress channel to the `files` coordinator, which is the only caller
of `OnProgress`; the indexing goroutine contract documented on `OnProgress`
stays true and concurrent readers never call the callback or mutate the
command's progress state. File-level `files` progress remains in folder order;
OCR page progress is supplemental and may interleave across files, but all
events reach the callback from the coordinator.

`cmd/idxr` progress text adds an `ocr` case naming the PDF path and page
count, for example `OCRed 3 of 12 pages of scan.pdf`; `--quiet` continues to
suppress progress lines. The TUI progress view handles the `ocr` phase with a
page-count label and the file path. Existing JSON documents gain no new keys;
per-page problems are already carried in the existing `problems` list as the
file's reason, with page numbers and reasons, and the text summary prints that
reason. Per-page failures do not abort the run or stop other files.

`extract.OCRExtractor` receives a context and is used by `Indexer.OCR`. The
zero value looks up `tesseract` and `pdftoppm` on `PATH` and probes the
tesseract version; its finder and version probes are replaceable fields so a
test can supply fake programs or make OCR unavailable without requiring the
real OCR tools. Session options, the shared session, the headless command
environment, and the indexer pass the extractor through. The TUI source viewer
only reads cached text and needs no OCR extractor field.

### D7. Doctor check

`internal/doctor` adds check name `ocr` in report order immediately after
`pdftotext`. New probes resolve `tesseract` and `pdftoppm`, and read their
versions with bounded fixed-argument `-v`/`--version` commands using the same
restricted version parsing and timeout rules as `pdftotext`. When both are
present the check is `ok` and its detail names the paths and versions. When
either is missing it is `warn`, its detail names the missing binary and says
scanned PDF pages are not OCRed, and its hint names the package to install;
when a version cannot be read it is a `warn` with a bounded reason, still not a
failure. Missing OCR tools do not change the exit status and do not stop
indexing or `doctor`. Existing `pdftotext` behavior is unchanged. The setup
screen is not changed; the OCR check and README tell the person how to add the
optional tools.

### D8. Test seams and machine-independent fixtures

Existing fixture tests copy `testdata/notes/scan.pdf`, and their expected
counts, problem reasons, golden screens, and locator round-trip checks must not
change just because a developer or continuous-integration machine has
`tesseract` installed. The extractor test seam therefore includes a finder
returning not-found, and the existing index, TUI, command, and doctor test
harnesses pin OCR unavailable by default; OCR-specific tests opt in with fake
programs or fake probes. Doctor's `steadyProbes` and bench defaults pin both
new finders and version probes so the "everything present" check is not
machine-dependent. The PDF locator round-trip test uses the cached OCR page
text for an OCR chunk and `pdftotext` otherwise. The command/headless OCR tests
set fake OCR programs through the seam, and the full test suite is run with OCR
binaries unavailable and with fake OCR available; the real tesseract binary is
never required by the suite.

## Implementation Decisions

Decisions made while applying the change, where the design left a choice
open:

- **The limit comes before the input.** On Linux the address-space limit is
  applied with `prlimit` after each program starts, as for `pdftotext`, but
  the PDF is written to the renderer through a pipe only after both programs
  have their limit, and the recognizer's input is the renderer's output. No
  untrusted byte reaches either program before its limit is in place.
- **The process group is signalled only while its leader is unreaped.** The
  renderer leads the group. On Linux the pipeline waits for it with
  `waitid(WNOWAIT)`, kills the group (removing anything either program
  started), and only then reaps it, so the group id cannot have been reused.
  On other Unix systems the group is killed on timeout, overflow, and
  cancellation, before the leader is reaped; on Windows each process is
  killed. Pipes between the programs are `os.Pipe` pairs whose parent copies
  are closed after start, so a program that exits closes the pipe for the
  other.
- **A timeout names both programs** (`pdftoppm and tesseract did not finish
  within 1m0s`): which of the two stalled cannot be told reliably from the
  pipeline.
- **A page over the text budget does not make a file `incomplete`.** The
  budget is deterministic for unchanged content, so retrying would loop. Such
  a page is reported as `OCR text limit reached`, its result is not cached,
  and the file state is `done` unless a process failed. The budget is the
  lower of `OCRFileTextMax` and the `pdftotext` output limit the file is
  charged for, so a smaller test limit stays within the charge.
- **Every OCR text a file holds is charged to the budget**, used or not:
  cached hits, new results kept for the cache, and the text-layer pages,
  whose strings share one backing array.
- **Only the first eight refused pages keep a reason**, so a document of many
  pages does not hold one per page. The file reason lists fewer than eight
  pages when that is what fits in 512 bytes, so the `and K more` count is
  never cut off. A file whose every page has text but too few letters says
  `no text layer: the pages hold too little text`.
- **The OCR reserve is charged.** `pdfReserve` adds the candidate and
  remaining-page number lists and one cache record per page.
- **The reason when OCR is unavailable** keeps the old shapes with a suffix:
  `no text layer: the pages hold no extractable text, and OCR is
  unavailable: tesseract is not installed`, and `N of M pages have no text
  layer (pages ...); OCR is unavailable: ...`. With OCR available a mixed
  file says `N of M pages have no usable text (page 2: ...)`.
- **Order of page checks:** a process failure, then too little text, then
  confidence. A confidence is named by its whole-number floor, so 59.9 is
  `59 is below 60`. The confidence is the mean over word rows with text and
  a confidence of at least 0; a TSV row that is not a TSV row of tesseract
  (wrong column count, a non-number, NaN, or above 100) makes the whole
  output a process failure.
- **A cached row is trusted only if this build could have written it:** valid
  UTF-8 without NUL, confidence in 0..100, at most 4 MiB. Anything else is a
  miss and is recognized again. The text is read in the same query that
  checks its length, so a row over the remaining budget costs nothing.
- **Source views show only confident cached text.** `OCRPageText` returns a
  page only when its confidence is at least 60, so a refused page's text is
  never shown as if it were the page. A citation still checks that the
  cached range reproduces the passage, and otherwise falls back to
  `pdftotext`.
- **The engine identity accepts a leading `v`** in `tesseract --version`
  (`tesseract v5.0.0-alpha`), still restricted to the version characters.
- **Fixed environments:** the renderer runs with `LC_ALL=C`; tesseract with
  `LC_ALL=C` and `OMP_THREAD_LIMIT=1`, so one page does not take every core.
  `TESSDATA_PREFIX` is not passed: tesseract uses its built-in data path.
- **`ask` reports the problem count only.** Its JSON document has no
  problems key and none was added; `index` lists each problem with its page
  numbers and reasons, in text and JSON.
- **Tests that run the built binary** (process and E2E) run with a PATH that
  holds every program of the machine's PATH except `tesseract` and
  `pdftoppm`, so their recorded screens do not depend on the machine.
- **An `incomplete` file is retried on every run while the tools are there**,
  as specified. A page that always fails therefore costs its timeout on each
  run; the reason names it so the person can act.

## Risks / Trade-offs

- **OCR is slow on scanned PDFs** -> Only pages below the text minimum are
  sent to OCR, per-page progress shows work, the cache avoids repeated work,
  and the timeout plus cancellation bound a bad page. A large scanned PDF can
  still make an index run take many times longer than a text PDF.
- **Cache duplicates OCR page text already stored in chunks** -> Each cached
  page is needed to open a whole OCR page source and the page text for one PDF
  is bounded by the 64 MiB page-text budget; rows whose content hash no current
  PDF holds are pruned, and the README documents the extra index size.
- **False or poor OCR text can be cited** -> The fixed confidence threshold
  and minimum text rule reject low-quality pages, and page confidence is
  reported when a page is refused. A high-confidence wrong character can still
  occur; the confidence report and source view make the result visible.
- **OCR language and layout are fixed** -> The default `eng` model and fixed
  page segmentation mode work for common English scans and leave other
  languages or complex layouts as a documented limit for a later change. No
  configuration key is added in this change.
- **A two-process pipeline can leak a child on interruption** -> Both
  processes share a Unix process group and are killed and waited with a
  `WaitDelay` on every exit path; fake-program tests cover timeout, overflow,
  cancellation, and a stalled renderer. The same limits remain best-effort on
  platforms without a process-group or address-space mechanism.
- **Existing indexes and tests expect the old no-text wording** -> The
  migration is non-destructive, the existing "no text layer" substring is
  kept, and exact-reason tests, golden files, and README examples are updated
  in the same change. Old scanned PDFs are eligible for OCR on the next run
  only when tools are available.
- **Poppler is already required but `pdftoppm` is a second program** -> Both
  programs are in the same poppler package as `pdftotext`; `doctor` reports
  whichever is missing, and a missing renderer leaves OCR off rather than
  breaking PDF extraction.

## Migration Plan

Schema version 5 is additive and non-destructive: the migration creates
`ocr_pages` and adds `files.ocr`, marks existing PDF rows `legacy`, and keeps
files, passages, vectors, full-text rows, and egress confirmation. The cache
starts empty. On the next indexing run, PDFs left as `no_text` are read again
when the tools are present; other files remain unchanged. No source files are
modified. A version 4 build will refuse the upgraded index, so rollback means
removing the index file and letting the older build rebuild it, as with other
schema versions.
