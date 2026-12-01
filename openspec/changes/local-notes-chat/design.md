# Design

## Context

See `proposal.md` for motivation and `specs/` for behavior. This document covers
the technical shape only.

Constraints discovered on the target machine, which is also the first test
machine:

- Go 1.26.5, Node 24, Python 3.14.6, and no Rust toolchain.
- Ollama 0.34.4 runs on `localhost:11434`, but its model list holds no embedding
  model, only small chat models.
- Poppler's `pdftotext` 24.02 is installed. No OCR program is installed.
- SQLite 3.53 is available through language bindings, but the `sqlite-vec`
  extension is not, and no `sqlite3` command is on the path.

The tool is given to other people, so anything it needs beyond the binary must
be detected and explained at runtime.

## Goals / Non-Goals

**Goals:**

- One static binary, no runtime install, no server process, no daemon.
- Useful on a machine with nothing installed beyond the binary.
- Citations that resolve to an exact, verifiable location in a file.
- A terminal layout that keeps the same structure from 80 to 200 columns.

**Non-Goals:**

- Live file watching while the tool runs. Re-indexing happens when the tool
  starts, or on request.
- Multi-hop retrieval or query planning by the model.
- OCR, table reconstruction, or chart reading from PDFs.
- Bundling a model inside the binary.
- A plugin system, a web interface, or a server mode.

## Decisions

### Language and user interface toolkit: Go with Bubble Tea v2

Go gives a static binary, a fast start, and a mature terminal toolkit. Bubble
Tea v2 (`charm.land/bubbletea/v2`), Lip Gloss for layout, Glamour for Markdown,
and Chroma for code highlighting cover everything the interface needs.

Alternatives considered: Python with Textual would produce the interface faster,
because Markdown, highlighting, and split panes are built in, and Python's PDF
extraction is stronger. It loses on distribution: every handoff would need a
Python runtime or a bundler, and the binary would be large and slow to start.
Rust is not installed and adds build risk for no gain here.

Consequence: the Markdown rendering, code highlighting, and citation jump are
written by hand against Glamour and Chroma rather than inherited from a widget.

### Storage: one SQLite file, pure-Go driver, no vector database

The index is a single SQLite file written through `modernc.org/sqlite`, which is
pure Go, so `CGO_ENABLED=0` still produces a static binary.

Tables:

```
meta       schema_version, root_path, chunker params, embedding model, dims
files      path, size, mtime_ns, content_hash, status, reason
chunks     id, file_id, ordinal, text, first_line, last_line, page, char_start, char_end
chunks_fts FTS5 over (text, path)          -- BM25, unicode61 tokenizer
vectors    chunk_id, dims, scale, blob      -- int8 quantized
```

`chunks_fts` is an external-content table over `chunks`, so text is stored once.

Alternatives considered: `sqlite-vec` as an extension needs a C library and
either cgo or a loadable module, both of which break the single static binary.
A separate vector service contradicts the one-binary goal.

### Meaning-based search: brute-force cosine over quantized vectors

At this scale a linear scan beats an index. Estimated size and time:

```
 50,000 chunks x 768 dims
   float32   150 MB, ~30 ms single-threaded dot product in Go
   int8       38 MB, ~10 ms, recall loss under one percent on prose
```

The scan is split across goroutines and cancels when the query is replaced. The
scan is replaced by an approximate index only if a corpus passes roughly one
million chunks, which no expected user reaches.

Quantization: store the scale per vector, dequantize during the dot product, and
rank by cosine on the dequantized values.

### Retrieval merging: reciprocal rank fusion

Keyword and vector lists are merged with reciprocal rank fusion (RRF, k=60).
RRF needs no score calibration between BM25 and cosine, which weighted score
blending would require per embedding backend.

### Dependency ladder

```
level 0  keyword only                  always works
level 1  local embeddings and chat     detected through the Ollama HTTP API
level 2  remote embeddings and chat    OpenAI-compatible, key from keyring
level 3  bundled model                 rejected for this change
```

The binary always offers level 0. Levels 1 and 2 are additive. Level 3 was
rejected because it costs one hundred megabytes of binary, cgo or an ONNX
runtime, and weeks of work, to remove one setup step.

### PDF text: invoke poppler, do not parse PDFs in Go

`pdftotext -layout -enc UTF-8 - -` is run per file, reading the document from
standard input and writing text to standard output. Poppler separates pages with
a form feed character, so pages are split on `\f` with no temporary files.

Alternatives considered: Go PDF text libraries are weak on multi-column pages
and produce no layout; `pdfcpu` is structural, not a text extractor.

### Citation granularity: lines for Markdown, pages for PDF

Markdown chunks record first and last line plus a character range. The line
numbers are computed at index time by counting newlines, and the chunk text is
stored next to them, so the source view can verify what it shows.

A PDF chunk records page number and character range within that page. No line
numbers are invented for PDF.

### Chunking: structural first, size second

Markdown splits at heading boundaries, PDF splits at page boundaries. Any piece
larger than 1500 characters is divided with 200 characters of overlap. Text
below 40 characters for a page, or with fewer than 40 letters across a whole
file, is treated as having no usable text and is reported rather than chunked.

These are starting values, expected to be tuned against a real corpus; they live
in one settings struct and are recorded in `meta` so a change triggers a
rebuild.

### Streaming render: plain while streaming, rendered at completion

Glamour renders a whole document. Re-rendering it per token produces flicker and
quadratic work. While tokens arrive, the transcript shows plain wrapped text
with citation markers. When generation ends, the answer is re-rendered once with
Glamour, which adds highlighted code blocks and citation styling.

Alternatives considered: incremental Glamour renders debounced at a stable
paragraph boundary is possible later, but it is not needed to ship.

### Citation integrity: parse, validate, drop

The prompt labels each retrieved chunk with a number. After generation the
answer is scanned for `[n]` markers. A marker outside the prompt's range is
removed, and the answer is flagged as containing an unsupported reference. A
structured-output contract was rejected because small local models fail it and
degrade the prose for no benefit.

### Conversation memory: concatenated query, not a rewritten one

The prompt holds the previous two exchanges. The retrieval query is the current
question joined with the previous question. Asking the model to rewrite the
query was rejected: at 3B parameters it fails often enough to make retrieval
worse than the dumb concatenation, and it adds a round trip to every question.

### Focus model and layout

Three focus states: input, transcript, source. Tab moves forward, `esc` moves
back. `j`/`k` change the selected citation, `[`/`]` change the selected answer,
`enter` opens the source view.

The selected answer shows its full citation rail; other answers collapse to one
line. There is no permanent side pane, so the layout is one column at every
width and the only adaptation is path shortening in the rail.

### Credentials

The API key is read from the operating system keyring through D-Bus Secret
Service, with an environment variable as fallback. It is never written to the
configuration file. The configuration file holds backend choices and the
credential reference, not the secret.

### Concurrency

Bubble Tea's `Update` never blocks. Indexing runs in a goroutine with a context,
streamed to the interface as progress messages. A question runs as a command
with a cancellable context; cancel closes the stream, keeps partial text, and
returns focus to the input.

## Risks / Trade-offs

- **The pure-Go driver may lack FTS5 support** → verify in the first build with
  a two-line query against `chunks_fts`. If absent, fall back to the cgo driver
  for a non-static build, or implement BM25 in Go over an inverted index. This
  is checked before any other work.
- **Small local models write weak prose** → the design does not hide the model,
  because the status line names it, and the citation is the verification path.
  A keyword-only list remains when no model exists.
- **PDF tables become garbled text** → the no-text threshold and `-layout`
  reduce noise but do not solve tables. This is documented as a known limit
  rather than silently producing wrong answers.
- **Line numbers drift after an edit** → each chunk stores a content hash; the
  source view compares it and discloses a stale citation instead of showing
  shifted lines.
- **Brute-force scan cost grows with the corpus** → int8 quantization and a
  goroutine fan-out keep a personal corpus under a hundred milliseconds; a
  warning appears above the documented chunk ceiling.
- **Static binary plus poppler is still an external dependency** → PDF support
  degrades to a reported failure, and Markdown keeps working.
- **Streaming shows plain text first** → the rendered answer replaces it in
  place at completion; a brief change of appearance is accepted over flicker.

## Migration Plan

Greenfield: no data or users to migrate. Two internal version numbers are
written into `meta` so future changes are safe: the schema version, and the
chunker and embedding settings. A mismatch triggers a rebuild of the affected
part, and a user can always recover by deleting the cache directory, which is
never inside the indexed folder.

Rollback is deleting the cache directory and the configuration file; nothing
outside those paths is written.

## Open Questions

- Chunk size and overlap need tuning against a real corpus; the values are
  recorded in metadata so tuning is a rebuild, not a code change.
- Whether to add plain `.txt` sources is a scope question for a later change.
- Live folder watching with a file system event library is deliberately absent
  and can be added behind a setting without changing the specs.
