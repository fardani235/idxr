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

## Decisions made during apply

These were decided while implementing, where the design was silent or where
reading the libraries and testing against them showed it to be wrong. Each is
covered by tests.

### A1. The HTML rules are one package

The web source's rules were unexported in `internal/web`, which the extractor
cannot import without taking the fetcher with it. They moved, unchanged, to
`internal/htmlrules` (`DropTags`, `BlockTags`, `Formatting`, `TooManyTokens`,
`Measure`, `Walk`, `Hidden`, `Dropped`, `Prune`), and `internal/web` names
them from there. A saved page and a fetched page are read by the same code.

### A2. The canonical text of HTML is plain text, not Markdown

The proposal says "Markdown-like"; D2 says headings come from the elements and
the text is never parsed again. The second is what is built: the canonical
text holds no syntax. Blocks are separated by an empty line, list items and
table rows by a line break, table cells by ` | `, `br` is a line break, and
the text of `pre` is kept. A heading is a block of one line. A section starts
at its heading and ends where its text ends, so the white space between two
sections belongs to neither. The text is written twice, once to learn its
size, so the buffer is exactly the text.

### A3. Character sets

A declaration is looked for in the head, up to 64 KiB, with the tokenizer, so
one inside a script or a comment is text; and in an XML declaration at the
start, for XHTML. A declared UTF-16 without a byte order mark is read as
UTF-8, as a browser does: the declaration was readable as ASCII. Decoding
runs twice, once to learn the size, so no buffer grows.

### A4. The archive preflight walks the directory, and trusts no count

D4 has the preflight read the entry count and directory size from the end
record. `archive/zip` does not stop at the declared count: it reads directory
entries from the declared offset for as long as they parse, and compares the
count modulo 65,536 afterwards. An archive that declares 3 entries and holds
100,000 would pass a check of the declared numbers. So the preflight walks
the entries itself and requires that exactly the declared number of them end
exactly where the end record begins. To leave `archive/zip` no choice of its
own, the layout is held to the plain one: the end record is the last one in
the file and its comment ends the file; there are no bytes in front of the
archive or between the directory and its end record; one disk; and when the
ZIP64 record is used only because of a directory of exactly 0xffff bytes,
both records must agree. Anything else is `unreadable`. After opening, the
number of entries is compared with the preflight's once more. A fuzz test
holds the two parsers to the same count.

Three more rules of the archive reader: a part whose name two entries have
is not read (readers disagree about which one counts); an entry flagged as
encrypted is refused; and a part is read into one buffer of the size it
declares, which is within the budget, and is refused when it holds more or
less. What is read is taken from the budget each time, so a spine that names
one large chapter many times stops at the budget.

### A5. The size of the tree is decided before the parse

D2 has the web source's `tooManyTokens` precheck bound the tree before the
parse and `measure` check it after. An independent review of this change
found the precheck unsound: three kinds of page pass it and parse to
millions of nodes from a few kilobytes, hundreds of mebibytes before the
tree is measured.

- A formatting element (`a`, `b`, `i`, `font`, and ten more) that is open
  when a block ends is made again in every block that follows. The precheck
  charges for the open ones, but whether one is open is decided by the whole
  tree construction: a tag that closes itself (`<b x/>`) is open to the
  parser and was not charged, and an end tag the parser ignores, because an
  element such as `select`, `object`, or a table cell stands between,
  was counted as closing it.
- An end tag makes a node in two cases, `</br>` and `</p>` with no paragraph
  open, and end tags were not counted at all.
- Inside `svg` and `math` the parser reads the text of a `title` or a
  `script` as markup, and a CDATA section as text; a tokenizer run
  beforehand does not.

No count can follow the tree construction, so the page is changed instead.
One pass over the tokens, `prepareHTML`, rewrites every formatting tag as an
unknown element with its attributes kept (so a hidden one still hides its
text) and every `svg` and `math` tag as an unknown element that the text
writer drops. The parser then has no formatting element to make again,
never enters foreign content, and reads exactly the tokens the pass read.
Two things the parser did for formatting elements are done by the pass
instead, both found by a second review of the rewriting. A new `a` or
`nobr` closes the one that is open, so a page of anchors that are never
closed does not nest past what the parser accepts. And a formatting element
that is hidden (`hidden`, `aria-hidden`, an inline `display:none` or
`visibility:hidden`, or a navigation role) hides, in a browser, every block
after it until it is closed, because the parser makes it again in each;
the rewritten element would hide only its own block, and the rest would be
indexed, which is the text meant only for a program that the hidden rule
exists to keep out. The pass therefore writes nothing from such a start tag
to the end tag that closes it when the tags between are closed in order,
and nothing to the end of the page when they are not or the end tag never
comes. That hides at least what a browser hides, and more on a page that is
not well nested; a fuzz target holds the text to the words a browser shows.

The pass counts every token that makes a node: a start tag, a run of text,
a comment, a doctype, `</br>`, and a `</p>` that closes no counted
paragraph. The end tags that make no node are held to `MaxHTMLNodes` too:
the parser looks through its open elements for each, and a page of nothing
but end tags took minutes. A start tag makes at most three nodes (a table cell with the row
and the body it implies), so a page of at most `MaxHTMLNodes` counted tokens
parses to at most three times that, which is what the memory charge
reserves; `measure` then holds the tree itself to `MaxHTMLNodes`. The bound
is tested on the pages of the review, on 6,000 random pages of every kind
of tag the parser treats specially, and by a fuzz target. The precheck of
the web source is no longer called here. The text is unchanged by the
rewriting: formatting elements never start a block.

Two limits on attributes were added, because the tokenizer keeps a record
and a name for every attribute of the tag it is reading and the tree keeps a
record for each: `MaxHTMLAttrs` (400,000 for a document) and
`MaxHTMLTagAttrs` (10,000 for one element), counted from the bytes of each
start tag before the tokenizer reads it, by a function that reads a tag as
the tokenizer does and is tested and fuzzed against it. The raw text of an
element (`title`, `script`, and eight more) is not a tag whatever it begins
with and is not read ahead, so the work is in proportion to the page; the
review found it quadratic before.

The same pass closes self-closed elements of XHTML chapters (`<title/>`,
`<div/>`), which the HTML parser would leave open; chapters with an empty
self-closed title are common, and without this the title takes the chapter.

The parser itself refuses more than 512 open elements, so a page nested
deeper is `unreadable` before `MaxHTMLDepth` (1000) is reached; the check
stays for a parser that allows more.

### A6. Bounds on the XML parts

`encoding/xml` builds the whole attribute list of a tag before returning it,
and its `Token` keeps a record for every open element and for every
namespace declaration of every open element, however often a tag repeats
one. The review reached 709 MiB from a 63 KiB `.docx` of nested tags of
nothing but declarations. The parts are therefore read with `RawToken`, and
the reader keeps the open elements and the namespaces itself, within
bounds: `MaxXMLDepth` (256 open elements), `MaxXMLTokenBytes` (1 MiB for one
tag or one run of text, enforced by the reader the decoder pulls its bytes
from), 1,024 namespace declarations in scope at once, and 256 bytes for an
element name or a prefix. It checks that end tags match, and resolves the
namespace of an element only as far as the three namespaces DOCX tells
apart. A part that passes a bound is `unreadable`. A run of more than 1 MiB
of text without any markup is refused with it; Word splits runs far below
that.

### A7. DOCX details

Elements are matched by namespace, in the transitional and the strict form,
whatever the prefix. A `w:p` inside an open paragraph is part of it. The
`mc:Fallback` of an alternate content is skipped: it repeats its choice.
`w:cr` is a break like `w:br`, and `w:noBreakHyphen` is a hyphen. A line
break or another control character inside the text of a run is a space, so a
paragraph is one line whatever the XML holds. A document without `w:body` is
`unreadable`.

### A8. EPUB details

A spine with no chapter, because it is empty or because none of its items is
a linear, non-navigation XHTML or HTML item, is `unreadable`. A spine item of
another media type is not a chapter and has no number. Only the paths of
chapters are resolved and checked: a manifest may name remote resources for
other items. The manifest and the spine are each held to 10,000 items. Of two
manifest items with one id the first counts. An `EncryptedData` is judged by
its own `EncryptionMethod`, not by that of a key inside it; a chapter that
the list names as an obfuscated font is scrambled text, and makes the book
`unreadable`. An href that is not a URL, as a file name with a bare `%` is,
names the entry of exactly that name, with nothing decoded, under the same
rules. A chapter is
decoded within `min(4 x its bytes + 1 KiB, MaxHTMLDecoded)`. A problem of a
chapter names it: `chapter 3: ...`.

### A9. Locators

`internal/locator` writes every locator from a `Place`. A stored citation
has no character range, so its locator is the heading (or `document`),
`paragraph N`, or `chapter N` alone; the same holds for exports of stored
conversations.

A heading inside a locator is one clean line (`safetext.Line`): before this
change a locator held numbers only and was written to the terminal as it
was. The separate heading beside a locator is left out by the kind of the
file (`locator.Beside`), not by comparing strings, so a Markdown heading
that reads `line 3` is still written.

The prompt sent to a model redacts the heading of a source. The locator of
an HTML source holds the heading too, so the heading is redacted there
(`locator.RedactHeading`), for the passage and for a section offered in its
place; a locator that does not have the expected shape keeps nothing of the
heading. The heading is redacted as the locator writes it, on one clean
line, and not as the file has it: the review found that a value split in
the file by an invisible character passes the scan and is whole again in
the cleaned locator.

In the rail and in the title of the source view, a locator that names a long
heading is shortened in the heading; the character range stays whole.

### A10. Source views

`sourceKind` decides how a hit is shown: its kind, or, for a hit of no known
kind, a PDF when it names a page and Markdown otherwise. The view of every
kind but PDF is built from one canonical text, extracted again. A stored
HTML citation whose heading is no longer in the page opens the page at its
top and says so; a stored EPUB citation whose chapter is gone says so. The
stale notice of a Word document says `paragraphs` where a text file's says
`lines`.

### A11. What reading is charged

The charges are upper bounds over everything a file of the kind could hold,
and the 1 MiB a file may grow by before it is read can expand to the whole
archive budget. A small HTML file is charged about 176 MiB, a DOCX 138 MiB,
and an EPUB the whole budget of 256 MiB, so files of these kinds are read
one at a time among themselves; an HTML file or a DOCX still shares the
budget with one Markdown file. Measured peaks of files built to hold the
most are at most half of the charge. The README says so under Limits. A size-proportional charge would need the slack
to be charged differently, and is a candidate for a later change.

### A12. The fixture of an unsupported file

`testdata/notes/todo.txt` was the fixture of a file that is skipped. It is
now `todo.csv`, so the fixture folder still holds one, and its counts and
recorded screens are unchanged. The setup screen's sentence about the folder
names the six kinds; the recorded screens changed in those two lines only.

### A13. Left as designed, and worth knowing

- Hidden text is only what the web rules see: the `hidden` attribute,
  `aria-hidden`, and inline styles. Text hidden by a class, and hidden text
  of a Word run (`w:vanish`), is indexed. Sources are reference text to the
  model, never instructions, as for every other kind.
- The main part of a DOCX is `word/document.xml` by name, as D3 says, and not
  the target of the package relationship. Word, LibreOffice, and pandoc
  write that name.
- An `unreadable` file is read again by every run, as before this change; a
  damaged archive in the folder is therefore opened on each run.
- An EPUB chapter is one section: its headings are text. `.htm` is not
  indexed; the spec names `.html`.
- The token check of the web source has the gaps of A5 for fetched pages: a
  page built for it can parse to a tree far above the node limit before the
  tree is measured and the page refused. It is bounded by the 5 MiB page
  limit and by the one page a fetch holds at a time, and `idxr web` is not
  changed here; it should take the same preparation in a change of its own.
- `TestRecallIsMemoryOnly` in `internal/tui` failed intermittently on the
  commit before this change too: it snapshotted the session store while a
  save could still be finishing. It now waits for both exchanges to be saved
  before taking the snapshot.

### A14. Fixes from the implementation review

- `contentCharset` searches the original string with ASCII-only case folding,
  so a non-ASCII letter before `charset` cannot shift an offset or panic.
- The heading writer propagates a heading text overflow to the document
  writer, so oversized heading text is refused as `too_large` rather than
  dropped or truncated.
- The current-file view of a changed HTML citation carries the change notice
  like the other document kinds.
- The XML reader allows the `<` lookahead that ends a text run at exactly
  `MaxXMLTokenBytes`, while a run or tag past the limit is still refused.
- The EPUB manifest and spine item limits count duplicate and nonlinear
  entries before those entries are skipped.
- The `watch-mode` specification delta records watcher coverage for all four
  new extensions.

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
