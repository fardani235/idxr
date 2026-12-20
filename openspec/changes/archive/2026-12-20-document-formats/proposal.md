# Proposal

## Why

People keep documents beside their Markdown notes: plain text files, saved
HTML pages, Word documents, and EPUB books. Today `idxr` silently skips all of
them because only `.md`, `.markdown`, and `.pdf` are indexed. Those files
should be searchable and citable with locators that match their structure,
without changing the existing chunker, index schema, or model path.

## What Changes

- Index four more document formats, with source kinds and extensions:
  `.txt` as `text`, `.html` as `html`, `.docx` as `docx`, and `.epub` as
  `epub`. Each has a fixed size limit and an extraction path bounded in
  uncompressed data, entries, nodes, and output text.
- Extract plain text as UTF-8 lines, HTML through the existing HTML parser
  and character-set decoding into a heading-preserving Markdown-like canonical
  text, DOCX from `word/document.xml` as ordered paragraphs, and EPUB from
  the container, package spine, and XHTML chapters in reading order.
- Reuse the existing chunker and its boundary rules: Text is chunked with
  line locators; HTML uses heading paths and character ranges; DOCX uses
  paragraph numbers (one paragraph per canonical line); EPUB uses chapter
  numbers and character ranges within each chapter. No new index schema
  version or configuration version is required.
- Extend the kind filter with `kind:text`/`kind:txt`, `kind:html`,
  `kind:docx`, and `kind:epub`, preserving `kind:md`/`markdown` and `pdf`.
- Extend source views, stored citations, contents opening, and the editor
  action for the new kinds: source display re-extracts the canonical text from
  the file, verifies the hash/range for citations, marks the cited passage,
  and shows the kind-aware locator (line, heading path, paragraph, or chapter).
  A changed file keeps the existing stale-citation behavior.
- Report new formats with the existing status and problem reasons: missing or
  malformed archive parts, unknown declared HTML charsets, oversized files,
  and files with too little text are `unreadable`, `too_large`, or `no_text`
  as appropriate; no file is written inside the folder.
- Update README, command/filter help, limits, fixtures, and tests for the new
  formats. No new Go dependency is needed: `golang.org/x/net/html` and
  `golang.org/x/net/html/charset` are already module dependencies and the
  archive formats use the standard library.

## Capabilities

### New Capabilities

- `document-formats`: text, HTML, DOCX, and EPUB extraction, their locators
  and chunk boundaries, bounded archive/parser limits, source display, and
  citation behavior.

### Modified Capabilities

- `corpus-indexing`: source discovery includes the new extensions and kinds,
  document chunk boundaries and locators include the four formats, kind
  filters accept them, and indexing memory/size bounds cover their extraction.
- `cited-chat`: the citation rail and source view describe and open the new
  kind-aware locators.
- `corpus-contents`: new file kinds appear in the outline and open in the
  source view at the top of the document or first chapter.
- `watch-mode`: the watcher covers every indexed document extension, including
  `.txt`, `.html`, `.docx`, and `.epub`.

## Impact

- `internal/extract`: new text, HTML, DOCX, and EPUB extractors with shared
  canonical-text results, bounded inputs/archives, and kind-aware document
  re-extraction for source views; extend `Kind`, `KindOf`, and `Walk` support.
- `internal/chunk`: reuse existing window/section logic for line, heading,
  paragraph, and chapter locators without adding a second chunker.
- `internal/index` and `internal/search`: read limits, memory charges, status
  reasons, kind filters, outline behavior, and kind-aware locator fields in
  existing columns; no schema migration is required.
- `internal/tui`, `internal/contents`, `internal/conversation`, `internal/watch`,
  `cmd/idxr`: kind-aware source views, citation locators in
  copied/exported/stored citations, contents opening, watcher coverage for the
  new extensions, and editor behavior for non-line locators.
- Tests and fixtures for plain text, HTML charset/headings, DOCX paragraphs
  and archive failures, EPUB spine/chapter order and archive failures, filter
  kinds, source views, stale behavior, candidate/contents integration, and
  memory/archive bounds. README and help updates.
