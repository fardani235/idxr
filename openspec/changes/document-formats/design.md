# Design

## Context

See `proposal.md` for motivation and the specs for required behavior. The
existing pipeline is built around `extract.Kind` (`markdown`, `pdf`) in
`extract.Walk`, `Indexer.read`, `chunks`/`chunk_sections`, search filters, and
the TUI source view. The schema is version 5 and config version 2.
`golang.org/x/net/html` is already a direct module dependency: the web source
uses `html`, `html/atom`, and `html/charset`; mail uses only `html`/`atom`.
`archive/zip`, `encoding/xml`, and `unicode/utf8` are standard library.

Existing locator columns on `chunks` and `chunk_sections` are `first_line`,
`last_line`, `page`, `heading_path`, `char_start`, and `char_end`; conversation
citations store `path`, `kind`, `first_line`, `last_line`, `page`, and
`heading` only, with no character range, hash, or passage text. The chunker
already owns character windows, overlap, line cursors, and section bounds.

## Goals / Non-Goals

**Goals:**

- Index `.txt`, `.html`, `.docx`, and `.epub` as kinds `text`, `html`, `docx`,
  and `epub` with bounded extraction and existing dependencies.
- Reuse the chunker windows, overlap, section caps, and per-file chunk limit
  by converting formats into canonical text/sections with explicit locators.
- Support lines for text, heading path plus character range for HTML,
  paragraph plus character range for DOCX, chapter plus character range for
  EPUB, and preserve existing Markdown/PDF/OCR locators.
- Make citations, stored/exported references, source views, contents opening,
  stale behavior, and editor behavior kind-aware without schema or config
  migration.
- Bound archive, parser, DOM, paragraph, and chapter work before memory grows
  and charge it to the indexing budget.

**Non-Goals:**

- Legacy `.doc`, slides, spreadsheets, images, OCR of document images, EPUB
  DRM/encrypted text, or executing HTML/JavaScript.
- Preserving visual HTML layout or link targets; only readable text and
  heading structure are indexed.
- Keeping obfuscated-font metadata; font-only obfuscation is ignored.
- Reading DOCX headers/footers/notes/comments/tracked changes, or EPUB
  CSS/non-spine content.
- Adding a configuration key, index schema migration, chunker replacement, or
  external program.

## Decisions

### D1. Source kinds and fixed limits

Add `extract.KindText = "text"`, `KindHTML = "html"`, `KindDOCX = "docx"`, and
`KindEPUB = "epub"`. `KindOf` accepts `.txt`, `.html`, `.docx`, and `.epub`
(extension case ignored as today); `Walk` needs no second discovery path.

Constants and bounds:

- `MaxDocumentBytes = 16 MiB` for text and HTML input;
- `MaxHTMLDecoded = 4*MaxDocumentBytes + 1024` for decoded HTML;
- `MaxDOCXBytes = 64 MiB`, `MaxEPUBBytes = 128 MiB`;
- `MaxArchiveEntries = 10_000`, `MaxZipDirectoryBytes = 8 MiB`;
- `MaxArchiveXMLBytes = 32 MiB` cumulative per archive (and per entry cap);
- `MaxDocumentText = 32 MiB` canonical text per file;
- `MaxHTMLNodes = 200_000`, `MaxHTMLDepth = 1000` per HTML document or EPUB
  chapter, with the existing web token-cost precheck;
- `MaxDOCXParagraphs = 100_000`, `MaxEPUBChapters = 2000`;
- existing `MaxChunksPerFile = 50_000`.

Over size is `too_large`; malformed archives/XML, unknown declared HTML
charset, missing required package parts, or encrypted text is `unreadable`
with a bounded one-line reason. Below `MinFileLetters` is `no_text`. No new
format writes inside the indexed folder. `readLimit` and `readCost` use the
same constants as the extractors.

### D2. Plain text and HTML

`extract.Text(data)` validates UTF-8 with no NUL (like Markdown) and returns a
single structureless section over the raw text; no Markdown syntax is parsed
in `.txt` files.

`extract.HTML(data)` returns a canonical document (`Text string`, `Sections
[]extract.Section`). Encoding: honor BOM or declared charset; an unknown
declared label is `unreadable`; without a declaration, valid UTF-8 stays UTF-8
and invalid UTF-8 decodes as windows-1252. Decoding is bounded by
`MaxHTMLDecoded`. Parsing uses `golang.org/x/net/html`; it applies the existing
web rules for hidden/dropped elements (`script`, `style`, `head`, `nav`,
`form`, `iframe`, `object`, `svg`, `math`, `template`, `dialog`, `frame`,
`embed`, `canvas`, controls, `hidden`/`aria-hidden`, etc.) and the
`tooManyTokens` precheck plus `measure` node/depth bounds before/after parse.
Dropped content contributes no text. Visible body text becomes canonical text;
headings `h1`–`h6` maintain a heading stack and produce explicit sections with
`HeadingPath`, `Level`, byte `Start`/`End`, and no Markdown re-parsing. Thus
body text beginning with `#`, `---`, a fence, or a list marker remains body
text and cannot create headings/front matter/code blocks. Heading titles and
paths use the existing `MaxHeadingChars`/`MaxHeadingPathChars` limits; the
section/heading work is bounded by the per-file chunk limit. Malformed but
parseable HTML still yields text; empty output is `no_text`.

### D3. DOCX and EPUB extraction

`extract.DOCX(data)` preflights the ZIP directory (D4), reads
`word/document.xml` with a streaming `encoding/xml` decoder, and returns
paragraph strings in document order. Only `w:p` elements inside `w:body`
(including `w:tbl`/`w:tr`/`w:tc` and content controls) are paragraphs; any
paragraph under `w:drawing`, `w:pict`, `w:txbxContent`, `w:del`, `w:moveFrom`,
`w:instrText`, `w:delText`, comments, headers, footers, footnotes, or endnotes
is ignored. Only `w:t` contributes text; `w:tab` and `w:br` become single
spaces, so every paragraph is exactly one canonical line. Empty paragraphs are
kept as empty lines so line number equals 1-based paragraph number. Paragraph
count is bounded by `MaxDOCXParagraphs` during parsing; exceeding it is
`too_large`. Missing/invalid `word/document.xml`, invalid zip, or truncated
XML is `unreadable`.

`extract.EPUB(data)` preflights ZIP (D4), reads `META-INF/container.xml` and
selects the first rootfile (`application/oebps-package+xml` preferred), parses
the package OPF with an XML charset reader, resolves each manifest `href`
relative to the OPF directory with percent-decoding and `path.Clean` (refusing
absolute paths, schemes, or paths escaping the archive), and walks spine
`itemref`s in order. Skip `linear="no"` and `properties` containing `nav`, and
only select XHTML/HTML manifest items; chapter numbers count all selected
spine items in order, including empty ones, and max chapters is 2000. Each
chapter XHTML is decoded with the same HTML rules as D2 and parsed per chapter
with the same node/depth/token bounds; malformed XHTML is read leniently like
HTML, while a missing/unreadable spine item or missing manifest idref,
missing file, or empty spine makes the file `unreadable`. Parse
`META-INF/encryption.xml`: font obfuscation algorithms
(`http://www.idpf.org/2008/embedding`, `http://ns.adobe.com/pdf/enc#RC`) are
ignored; any other encryption marks the book `unreadable` with an encrypted
content reason. XML declarations with non-UTF-8 encodings use the existing
`golang.org/x/net/html/charset` reader; unknown labels are `unreadable`.
Chapter numbering is shared by extraction, chunking, citations, contents, and
source views.

### D4. Archive preflight and memory charges

`archive/zip.NewReader` parses the whole central directory; checking entry
count after it is too late. Before calling it, a bounded preflight reads the
ZIP end-of-central-directory record from the file bytes (including ZIP64
counts when present) and rejects more than `MaxArchiveEntries` or a central
directory larger than `MaxZipDirectoryBytes` without building `zip.File`
records. Entry paths and uncompressed sizes are checked against the cumulative
`MaxArchiveXMLBytes` limit while reading; archive reads use `io.LimitReader`.

`readCost`/`readLimit` in `internal/index` use `extract` limits:
- Markdown/text charge input bytes plus bounded text/chunk/heading reserves;
- HTML charges input bytes plus `MaxHTMLDecoded`, HTML node/DOM reserve for
  `MaxHTMLNodes`, `MaxDocumentText`, chunk and section reserves;
- DOCX charges archive bytes plus `MaxZipDirectoryBytes`,
  `MaxArchiveXMLBytes`, `MaxDocumentText`, paragraph/section/chunk reserves;
- EPUB charges archive bytes plus `MaxZipDirectoryBytes`,
  `MaxArchiveXMLBytes`, `MaxDocumentText`, one chapter HTML DOM reserve, and
  chapter/section/chunk reserves.

ZIP directory, XML/HTML decodes, DOM parsing, paragraph/chapter records, and
output text are therefore within a fixed charge; HTML work parses one chapter
at a time for EPUB. Existing charge tests are updated deliberately.

### D5. Chunking and one locator formatter, no schema change

Canonical text is the source of truth; re-running the deterministic extractor
reproduces a passage. Existing windows/overlap are reused by format:
- text: one section, line range and char range;
- HTML: explicit heading sections from D2, line/char range and heading path;
- DOCX: one canonical line per paragraph, one section per non-empty paragraph,
  paragraph number in `FirstLine`/`LastLine` (equal to canonical line number),
  char range in canonical text; empty paragraphs create no section/chunk;
  `Chunk.Section` remains the sequential section ordinal;
- EPUB: chapters handled by a unit windower sharing the existing `windows`
  code (not `PDFLimit`'s page-minimum/skip behavior); `Page` stores chapter
  number, `CharStart`/`CharEnd` are relative to chapter text; empty chapters
  create no chunk but retain chapter numbers; no page-worded problem reasons.
- Existing Markdown/PDF fields keep current meanings; `files.pages` stays PDF
  page count (0 for new formats). No schema migration is needed.

A small pure `internal/locator` formatter is the single source for display
strings and heading deduplication:
- Markdown/text: `line N` or `lines N-M`;
- PDF: `page N` (empty/unknown legacy kind keeps old Page-takes-precedence
  behavior);
- HTML: `<heading or "document">, characters A-B`;
- DOCX: `paragraph N` or `paragraphs N-M`, plus `, characters A-B`;
- EPUB: `chapter N, characters A-B`.

`A-B` uses the stored rune range (1-based display of the 0-based exclusive
range). `Hit.Locator`, `Hit.SectionLocator`, and
`Conversation.Citation.Locator` call the formatter by kind; existing
Markdown/PDF output is byte-for-byte unchanged. A renderer helper suppresses
the separate heading when the locator already begins with that heading (export,
prompt attributes, citation/source headers) while JSON fields keep heading and
locator values. En-dash replacement is applied only to line-range locators, not
to heading paths or character ranges. `SectionLocator` uses the same kind rules.

### D6. Source views, stored citations, contents, and editor

`extract` exports a per-kind read-limit helper (`MaxBytes(kind)`) used by both
the indexer and source view. `sourceView` dispatches before any UTF-8 check:
- text: raw UTF-8 lines, line marking;
- HTML: re-extract canonical document, show text without claiming source HTML
  line numbers, verify stored char range/hash, mark range, show heading locator;
- DOCX: re-extract paragraphs as numbered lines (numbers = paragraph numbers),
  verify paragraph/char range and hash, mark paragraphs;
- EPUB: re-extract chapters, select `Page`, show chapter text without source
  line numbers, verify char range and hash, show chapter locator;
- Markdown/PDF keep current paths including OCR cache fallback.

All `isPDF := kind == "pdf" || Page > 0` shortcuts become kind-first checks,
with `Page > 0` fallback only for empty/unknown legacy kind. `buildSource`,
`buildPlaceSource`, `buildContentsSource`, `storedDoc`, contents opening, and
editor dispatch are updated accordingly. Contents opens text/HTML/DOCX at the
top, EPUB at chapter 1; `contents.Node.Count` shows `document` for readable
new kinds; outline lists new files with kind/status and no sections; JSON has
no new keys.

Stored citations hold path, kind, heading, first_line, last_line, and page
only: no char range, hash, or passage text. For a stored HTML citation the
source view re-extracts HTML and opens at the stored heading (or top if no
heading); DOCX opens at stored paragraph range; EPUB opens at stored chapter;
text opens at stored lines. No exact range mark is claimed for stored records.
Editor args gain a no-line mode: Markdown/text pass `+line`; HTML/DOCX/EPUB
open the file at the top without `+line`; PDF still refuses.

### D7. Indexing, filters, contents, and docs

`Indexer.read` adds text/HTML/DOCX/EPUB cases with the limits/statuses above.
Search kinds add `text`, `txt` (maps to text), `html`, `docx`, `epub`, keeping
`markdown`, `md`, `pdf`; invalid-kind error names accepted kinds. Contents
count/open changes are in D6. README, filter help, watch help, doctor folder
message, contents empty message, and examples are updated for supported
extensions, locators, ignored content, archive/size limits, and filter aliases.

### D8. Two implementation waves in one change

The change lands in two task waves matching the backlog note:

- **Wave 1: text and HTML end to end** — kinds/walk, extractors, chunking,
  `Indexer.read`/charges/statuses, filters, kind-aware locators/formatter and
  citation/source-view behavior for text/HTML, contents open/count, tests, and
  documentation for text/HTML.
- **Wave 2: DOCX and EPUB end to end** — archive extractors/preflight,
  paragraph/chapter chunking, locators/source views/citations/contents/editor,
  archive/parser bounds and charges, crafted tests, and documentation for
  DOCX/EPUB.

Integration checks run after both waves. Tests cover HTML encoding/Markdown
lookalikes/hidden nodes/deep nodes, DOCX text boxes/deletions/breaks/empty
paragraphs/long paragraph, EPUB rootfiles/percent paths/traversal/nav/nonlinear/
font-only vs text encryption/deep chapters, crafted zip directories/entries,
stored citations for all four kinds, large source views above 16 MiB, legacy
empty-kind locator behavior, filter errors, and peak memory.

## Risks / Trade-offs

- **Archive bombs and malformed XML** -> preflight ZIP directory/entry caps
  before `zip.NewReader`, cumulative uncompressed/XML caps, bounded token/DOM
  checks, and per-kind memory charges; errors are bounded and no files are
  extracted to disk.
- **HTML noise or structure spoofing** -> reuse web drop/hidden/token rules;
  derive HTML sections directly from heading elements without Markdown
  reparsing, so body text cannot create headings/front matter/fences.
- **DOCX scope is large** -> only main body/table paragraphs from `w:t` are
  read; text boxes, deleted/moved content, notes, headers, and images are
  explicitly ignored and tested.
- **EPUB packaging rules vary** -> first rootfile, URL-resolved in-archive
  paths, linear/non-nav XHTML spine selection, chapter numbering includes
  selected items, font obfuscation ignored while text encryption refuses, and
  malformed XHTML degrades like HTML.
- **Reusing existing locator fields is kind-polymorphic** -> all formatting is
  centralized in `internal/locator` with explicit empty-kind fallback and
  tests for every kind; no schema migration.
- **Stored citations lack char range/text/hash** -> stored views open by the
  stored kind/heading/line/page fields; changed files retain stale behavior.
- **Large books can be costly** -> paragraph/chapter/node/entry bounds and
  memory charges bound each file, and one EPUB chapter is parsed at a time.

## Migration Plan

No index schema migration or config version change is needed. Existing
Markdown/PDF rows and locator values are unchanged; new kinds appear on the
next indexing run. Removing the feature leaves existing rows intact; a later
indexing run by an older build does not recognize the new extensions, removes
those rows as removed files, and reports them as removed, while source files
stay untouched; restoring the newer build requires re-indexing those files. No
source files are modified or written inside the indexed folder.
