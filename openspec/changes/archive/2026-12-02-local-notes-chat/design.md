# Design

## Context

See `proposal.md` for motivation and `specs/` for behavior. This document covers
the technical shape only.

Constraints discovered on the target machine, which is also the first test
machine:

- Go 1.26.5, Node 24, Python 3.14.6, and no Rust toolchain.
- Ollama 0.34.4 runs on `localhost:11434`, but its model list holds no embedding
  model, only small chat models. (`nomic-embed-text` was installed while the
  tasks were applied, to verify the README command and the relevance floor.)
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
meta       schema_version, root_path, chunker params, embedding model, backend, dims, stale
files      path, kind, size, mtime_ns, content_hash, status, reason, pages
chunks     id, file_id, ordinal, path, text, heading_path, code_langs,
           first_line, last_line, page, char_start, char_end
chunks_fts FTS5 over (text, path)          -- BM25, porter over unicode61
vectors    chunk_id, dims, scale, blob      -- int8 quantized
```

`chunks_fts` is an external-content table over `chunks`, so text is stored once.
Triggers on `chunks` keep it in step inside the same transaction. `path` is the
path relative to the indexed folder; the absolute path is `root_path` joined
with it.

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

Measured after implementation, on the target machine (Core i7-6600U, four
threads): the int8 scan of 50,000 x 768 takes 29 ms, and top-10 recall against
exact float cosine on random vectors is 0.99. Slower than the estimate, and
still well inside the hundred-millisecond goal.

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

## Decisions made during implementation

These were open when the tasks were applied. Each was decided without asking,
and is recorded here so it can be revisited.

### Search

- **Keyword tokenizer is `porter unicode61`, not plain `unicode61`.** With the
  plain tokenizer the proposal's own example failed in testing: "what did we
  decide about pricing" ranked the Decision section last, because "decide" does
  not match "decided". The porter stemmer wraps the same tokenizer and fixes
  it. The cost is that stemming is English; other languages match exact words,
  as before.
- **A question becomes an OR of its words, ranked by BM25.** Requiring every
  word would return nothing for most natural-language questions. Text in double
  quotes is a phrase. A short list of English question words ("what", "the",
  "did") is dropped from unquoted input, so a question outside the corpus does
  not match every note. Every term is emitted as a quoted FTS5 string, so
  nothing typed is interpreted as query syntax.
- **Relevance floor.** Keyword: at least one word that is not a stop word must
  match. Meaning-based: cosine of at least 0.5. The 0.5 was checked against
  `nomic-embed-text` on the fixture notes: paraphrases sharing no keyword
  scored 0.56 to 0.64, unrelated questions 0.38 to 0.43. It is one value in
  `search.DefaultOptions` and needs re-checking for another embedding model.
- **Retrieval is bounded** to the best six chunks after merging twenty
  candidates from each ranking.
- **A failed embedding call at question time turns meaning-based search off for
  the rest of the run**, so the failure is reported once and later questions do
  not wait on a dead backend.

### Chunks and locators

- **Sizes and offsets count Unicode characters**, not bytes. A section or page
  above the maximum is cut into fixed windows of 1500 characters that step by
  1300, so neighbours share exactly 200. Windows are not snapped to word or
  line boundaries; the overlap covers the cut.
- **A Markdown section is the text from one heading to the next heading of any
  level.** Setext headings and front matter are recognised; a heading inside a
  fenced block is text. Chunks record the heading path and the language labels
  of their code blocks.
- **The stale check uses a per-file content hash**, recorded with every
  citation. When the hash differs, the source view shows the passage as it was
  indexed, never the shifted lines, and offers the current text and a re-index.
- **Markdown must be UTF-8.** A file that is not is reported, not guessed at.

### Files and the indexed folder

- **Symbolic links are not followed**, neither to files nor to directories. A
  link can point outside the chosen folder, loop, or list a file twice.
- **Every read goes through `os.Root`** opened on the folder. A path taken from
  the index cannot open a file outside it, even if the index was tampered with.
- **A folder that contains idxr's cache or configuration directory is refused**
  in the setup screen. Indexing a whole home directory would otherwise put the
  index inside the indexed folder, which the spec forbids.
- **An unreadable file is retried on every run**, so installing `pdftotext`
  later repairs the index without touching the files.
- **Limits:** Markdown 16 MiB, PDF 256 MiB, 50,000 chunks per file,
  `pdftotext` two minutes, 64 MiB of output, and on Linux 4 GiB of address
  space per file. A PDF is untrusted input to an external parser.
- **The 50,000-chunk limit is enforced while the file is chunked, not after.**
  The parser stops one heading past the limit and the chunker stops one chunk
  past it, and each reports that it stopped early, so the file is refused with
  the same reason. The sections and chunks built for one file follow the limit.
  Two tables still follow the file size, eight bytes per line and eight bytes
  per character of the section being cut, and both stay inside the 16 MiB size
  limit. Checking the count after the whole chunk list exists does not bound
  memory: a 16 MiB file of minimal headings holds about 8.4 million sections,
  which reaches roughly 4 GB at the rate measured on a 4 MiB file (968 MB).
  - Measured with the test's crafted file (2 MiB of `#` lines plus 40
    letters, about a million headings), as total allocation for the run: 1257
    MiB when every chunk was built first, 17 MiB now. The same file at 16 MiB
    now allocates 75 MiB, almost all of it reading the file itself, which is
    bounded by the 16 MiB size limit. The test fails above 32 MiB.
  - The parser can stop at headings because every heading opens a section
    that holds at least the heading line, and such a section always gives a
    chunk. More headings than the limit therefore always means more chunks
    than the limit, and stopping there refuses no file that would have fit.
  - The chunker's limit also bounds the size windows inside one section or
    page, so a small chunk size set in the configuration file cannot make one
    long section produce millions of windows. The limit applies to PDF pages
    the same way.
  - A function that stops early returns no partial result, only the report,
    so a caller cannot index a truncated file by mistake. `ParseMarkdown`,
    `chunk.Markdown` and `chunk.PDF` keep their signatures and run without a
    limit; the indexer calls the `...Limit` forms.
  - The reason keeps "more than the limit of 50000" but now reads "splits
    into at least 50001 passages, more than the limit of 50000". The full count
    is no longer known, because nothing past the limit is computed, and
    stating the old exact count would mean computing it.
  - Not changed: per-line offsets and the window offset table still grow with
    the file, not the chunk count: eight bytes per line of the file, and
    eight bytes per character of the one section being cut. They are bounded
    by the 16 MiB size limit, are not amplified by headings, and changing them
    was outside this fix.
- **Heading titles are cut at 200 characters, heading paths at 500, language
  labels at 40.** They are copied into every chunk of their section; without
  a limit one very long heading line multiplied the index several hundred
  times over.
- **Files are opened without blocking**, so a named pipe swapped in for a note
  cannot hang a run.
- **A warning appears above 200,000 chunks** when meaning-based search is on.
  This is the documented chunk ceiling.

### Backends and credentials

- **The local backend only talks to this machine.** Its address must be
  `localhost` or a loopback address; anything else is rejected, because the
  setup screen presents it as sending nothing anywhere. `OLLAMA_HOST` is
  honoured on a first run when it names this machine.
- **The remote endpoint must use `https`**, except on this machine. Redirects
  are refused, so the key and the passages cannot be moved to another host.
- **Key lookup order is keyring, then `IDXR_API_KEY`.** On a machine with no
  keyring a typed key is not stored anywhere; the screen says to set the
  variable. The configuration file holds the keyring entry name and the
  variable name only. The keyring library is `github.com/zalando/go-keyring`,
  which is pure Go on Linux.
- **The credential reference is confined to idxr's namespace.** The keyring
  service is always `idxr` and the variable name must start with `IDXR_`. A
  configuration file can therefore not name another program's keyring entry
  or an unrelated variable and have it sent as the API key.
- **A keyring key is bound to its endpoint.** The entry is named after the
  endpoint host (`api-key@host`). Changing the endpoint finds no key and asks
  for one, instead of sending the old host's key to the new host. A key in the
  environment variable cannot be bound this way; the README says so.
- **Sending data out needs a confirmation recorded on this machine.** The
  setup screen records, next to the index, what the user agreed to send and
  where. A configuration whose remote endpoint or remote choices differ from
  that record opens the setup screen with its disclosure lines instead of
  indexing, and sends nothing until confirmed. This covers a configuration
  file that was edited, copied in, or planted.
- **Connections are checked at connect time.** The local client, and the
  remote client when it uses plain `http`, refuse any resolved address that is
  not loopback, so a host name that resolves elsewhere is caught too.
- **A response body that sends nothing for five minutes is given up**, and a
  stream is cut at 32 MiB whatever it contains.
- **Local model names are held to `[A-Za-z0-9._:/-]`.** They are shown inside
  an install command, so a name must not be able to read as shell.
- **Responses are bounded:** one streamed answer 512 KiB, one stream line
  1 MiB, a whole response 64 MiB. Embeddings are checked for count, size, and
  finite values before they are stored.
- **The configuration file is JSON**, written atomically with mode `0600` in a
  directory with mode `0700`. Unknown keys are kept at every level.
- **When the local service has no chat model, the suggested command is
  `ollama pull llama3.2`.** The spec fixes only the embedding model command.
- **The prompt wraps each chunk in a numbered `<source>` element** and tells
  the model that sources are reference text, not instructions. A chunk that
  contains the wrapper's own tags has them neutralised. The model has no tools,
  so the most a hostile note can do is change the wording of an answer.

### Settings changes

- **A changed embedding setup marks the index stale and waits.** It does not
  start re-embedding by itself: with a remote backend that would send the
  corpus on a settings change. `ctrl+r`, or the next start, rebuilds.
- **A changed chunk setting** (only possible by editing the configuration
  file) re-reads every file on the next run and says so in the summary.

### Interface

- **Everything shown is stripped of terminal control characters at display
  time**: note text, PDF text, file names, model output, model names, and
  error bodies. Stored text stays verbatim so locators still round-trip.
- **Rendered output is cleaned as well, and so is every finished frame.** The
  Markdown renderer decodes character references, so `&#27;` in an answer
  became a real escape byte after the input had been cleaned. The renderer's
  output and the whole screen are now reduced to text and colour sequences.
- **An answer is only given to the Markdown renderer inside limits:** 128 KiB,
  six levels of nested quotes and lists, a bounded document tree, and three
  seconds. Outside them it is shown as plain wrapped text. A hundred nested
  block quotes, a hundred characters of input, exhausted memory before this.
- **Zero-width joiners are kept.** They are needed for emoji sequences and for
  several scripts. The cost is that a path can contain an invisible
  character; it cannot move the cursor or hide other text.
- **Links in answers are never clickable and images are never loaded.**
  Glamour's hyperlink sequences are removed after rendering, and its image
  loading is switched off; the address stays visible as text.
- **An answer with no valid marker lists the passages the model was given**,
  with a notice, so it can still be checked. A marker list such as `[1, 2]` is
  accepted and split. Markers inside code are left alone.
- **When the chat backend fails before any text arrives**, the answer falls
  back to the ranked passages with the reason.
- **The transcript renders only the answers near the window.** The first
  version rendered all of them, and a thousand answers took 2.5 s to draw
  after a resize; it now takes 12 ms.
- **The status line drops the folder before anything else** on a narrow
  terminal; counts, mode, and model identity stay.

### Build and layout

- **`go.mod` requires Go 1.26.11.** `govulncheck` found eighteen reachable
  standard-library vulnerabilities in Go 1.26.5, the version on the target
  machine, mostly in `net/http` and `crypto/tls`. `golang.org/x/net` was
  raised to v0.63.0 for the same reason. The scan is clean after both.
- **Four packages beyond the layout in the tasks:** `internal/safetext`
  (display cleaning), `internal/settings`, `internal/vec` (quantization and
  scan, used by both `index` and `search`), and `internal/config`.
- **An independent security review was run on the finished code** and its
  findings were fixed, each with a regression test: renderer blow-up on nested
  input, control characters through character references, an unconfirmed
  configuration sending data out, a crash on wide-character file names, index
  amplification through long headings, and quadratic section parsing.
- **End-to-end tests exist at two levels.** `internal/tui` runs the real
  program loop with terminal key bytes on a pipe, in-process. `cmd/idxr`
  builds the binary and drives it in a `tmux` session; those are opt-in
  (`IDXR_E2E=1`) because they start a detached terminal session.
- **The first real run of the `tmux` tests found three faults in the tests,
  none in the program**, fixed in the tests only:
  - The release test asked an unrelated question after a related one and
    expected nothing to be found. The spec searches a question together with
    the previous one, so the bread note was correctly found again. The
    unrelated question is now asked first.
  - The script sent keys 40 ms apart, but the terminal input decoder waits
    50 ms after a lone escape byte before deciding it is the Escape key, so
    Escape followed by `ctrl+c` was read as one alt+ctrl+c key and the
    program did not quit. The script now waits 150 ms after Escape, as a
    person's keystrokes would.
  - Two checks looked for a sentence on one screen line where the program
    wraps it. They now compare the screen with its line breaks removed.
- **The README's three interactive starts are checked by an opt-in test**
  (`TestEndToEndReadmeStarts`): `idxr ~/notes`, then `idxr`, then
  `idxr --setup`, in one terminal with the same configuration and index. They
  run in a temporary home, not the real one, so the check reads, writes, and
  indexes nothing of the user's.
- **`tmux` needs a short socket directory.** It puts its socket under
  `TMUX_TMPDIR`, else `TMPDIR`, and a Unix socket path is limited to 108
  bytes. With a long `TMPDIR` the tests cannot start a session; setting
  `TMUX_TMPDIR` to a short directory (`$XDG_RUNTIME_DIR` was used) fixes it.
  The README says so.

## Risks / Trade-offs

- **The pure-Go driver may lack FTS5 support** → checked first, and retired:
  `modernc.org/sqlite` v1.64.0 provides FTS5 with BM25. The test
  `TestFTS5AvailableWithBM25Ordering` fails if a later driver version drops
  it. No fallback was needed.
- **Small local models write weak prose** → the design does not hide the model,
  because the status line names it, and the citation is the verification path.
  A keyword-only list remains when no model exists.
- **PDF tables become garbled text** → the no-text threshold and `-layout`
  reduce noise but do not solve tables. This is documented as a known limit
  rather than silently producing wrong answers.
- **Line numbers drift after an edit** → each file stores a content hash, and
  every citation carries it; the source view compares it with the file on disk
  and discloses a stale citation instead of showing shifted lines.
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
- The meaning-based relevance floor (cosine 0.5) was checked on one embedding
  model and twelve chunks. It needs the same check on a real corpus and on any
  other embedding model.
- English stemming helps English notes only. A per-folder language setting is
  a later change.
- Whether to add plain `.txt` sources is a scope question for a later change.
- Live folder watching with a file system event library is deliberately absent
  and can be added behind a setting without changing the specs.
