# Tasks

## 1. Foundation and risk checks

- [x] 1.1 Create the Go module `idxr` with `cmd/idxr` and the package layout `internal/extract`, `internal/chunk`, `internal/index`, `internal/search`, `internal/llm`, `internal/tui`. Verify `go vet ./...` and `CGO_ENABLED=0 go build -o /tmp/idxr ./cmd/idxr` both succeed.
- [x] 1.2 Risk check: open a database through `modernc.org/sqlite`, create an FTS5 table, insert rows, run a `MATCH` query and check BM25 ordering. Verify with a test that fails when FTS5 is unavailable; if it fails, record the fallback in `design.md` before continuing.
- [x] 1.3 Add Bubble Tea v2, Lip Gloss, Glamour, and Chroma, and render a static screen with a heading, a fenced Go block, and a paragraph. Verify by running the binary at 80 and 120 columns and checking the layout does not break.
- [x] 1.4 Write the settings struct for chunk size, overlap, minimum text, and embedding model, with defaults from `design.md`. Verify a test asserts the defaults and that they are written into index metadata.

## 2. Extraction and chunking

- [x] 2.1 Implement the folder walk with the selection rules: `.md`, `.markdown`, `.pdf` only, hidden entries and `.git` skipped, unsupported files silent. Verify with a fixture tree test asserting the exact returned file list.
- [x] 2.2 Implement Markdown extraction that keeps heading hierarchy and fenced block content with language labels. Verify with table-driven tests covering nested headings, a code block inside a section, and a block with no language.
- [x] 2.3 Implement PDF extraction by running `pdftotext -layout -enc UTF-8`, splitting pages on the form feed character. Verify with a checked-in fixture PDF that the page count and a known sentence on a known page are correct.
- [x] 2.4 Handle a missing `pdftotext` by reporting each PDF as unreadable with the program name, while Markdown still indexes. Verify by running the extractor with a `PATH` that excludes poppler.
- [x] 2.5 Implement the no-text rule for a page and for a whole file. Verify with an image-only PDF fixture and a three-character Markdown file, both reported with a reason and neither producing chunks.
- [x] 2.6 Implement chunking: Markdown at headings, PDF at pages, split above the maximum size with the configured overlap, never crossing a page or a top-level section. Verify with a test asserting ordered coverage of every source character and the exact overlap length between neighbours.
- [x] 2.7 Compute locators: first and last line plus character range for Markdown, page and character range for PDF. Verify that reading the stored range from the file reproduces the stored chunk text exactly.
- [ ] 2.8 Enforce the per-file chunk limit while the file is read: the parser stops one heading past the limit and the chunker stops one chunk past it, each reporting that it stopped early, so a file made of minimal headings is refused without building its full chunk list. Verify with a crafted 2 MiB Markdown file of `#` heading lines plus 40 letters: assert the file is refused as too large and that cumulative allocation for the run stays under a fixed bound.

## 3. Index

- [x] 3.1 Create the schema from `design.md` with a schema version and settings fingerprint in `meta`. Verify that opening an existing index twice performs no writes and that a version mismatch is detected.
- [x] 3.2 Write files and chunks transactionally, one transaction per file, with a content hash per file. Verify with a test that a failing file insert leaves no partial rows for that file.
- [x] 3.3 Implement incremental update: skip a file whose size and modification time are unchanged, re-index when either changed, delete chunks of removed files. Verify with a temp folder mutated between two runs, asserting the second run's work count and final chunk count.
- [x] 3.4 Make indexing interruptible while keeping the previous index usable. Verify by cancelling a run mid-way through the context and then running a query against the previous index.
- [x] 3.5 Place the index under the user cache directory, keyed by a hash of the absolute folder path. Verify with a test that snapshots every entry and modification time inside the folder before and after indexing and finds no difference.
- [x] 3.6 Emit progress as completed files over a total. Verify with a fake folder of twenty files that the progress values are monotonic and end at twenty.

## 4. Search

- [x] 4.1 Build the keyword query with correct quoting for terms and phrases. Verify with tests for a single term, a quoted phrase, a mixed query, and a query with no match.
- [x] 4.2 Implement int8 quantization, dequantization, and cosine ranking over stored vectors, scanned across goroutines. Verify with synthetic vectors that ranking matches the exact float ranking and that recall stays above the recorded floor.
- [x] 4.3 Index embeddings in batches, record the model identity and dimensions, and detect a model change. Verify with a fake embedder that a model change marks meaning-based search unavailable and names the recorded model.
- [x] 4.4 Merge keyword and vector results with reciprocal rank fusion. Verify that a chunk present in both lists outranks a chunk present in only one, and that a chunk present only in the vector list still appears.
- [x] 4.5 Apply the relevance floor and return an empty result when nothing clears it. Verify that a nonsense query returns no chunks, not the highest-scoring chunk.

## 5. Backends

- [x] 5.1 Implement the local client: list models, detect a chat model and an embedding model, and stream chat completions. Verify against a fake HTTP server that streams three tokens and then closes.
- [x] 5.2 Implement the OpenAI-compatible client with streamed server-sent events. Verify against a fake server that splits events across chunk boundaries.
- [x] 5.3 Store the API key in the operating system keyring with an environment variable fallback. Verify with a test that writes the configuration and asserts the key text does not appear anywhere in the file.
- [x] 5.4 Degrade to keyword search when the embedding backend is unreachable. Verify with a fake server that returns a connection error, asserting the run completes and reports the backend address once.

## 6. Setup flow

- [x] 6.1 Build the setup screen with folder, chat backend, and search mode, showing detection state and the exact install command for a missing model. Verify with a scripted key sequence test that the exact command text appears for a missing embedding model.
- [x] 6.2 Read and write the configuration file under the user configuration directory with permissions `0600`. Verify with a test that checks the mode and that unknown keys survive a rewrite.
- [x] 6.3 Route a first run with no configuration to setup, and a configured run to chat. Verify with two scripted starts against different temporary configuration directories.
- [x] 6.4 Make settings re-enterable: a chat backend change keeps the index, an embedding model change marks it stale with a message. Verify both with tests that assert the index metadata and the on-screen notice.

## 7. Chat interface

- [x] 7.1 Build the transcript with streaming append, autoscroll, and a viewport over long history. Verify with a benchmark or test that a thousand messages stay responsive and that scrolling up stops autoscroll.
- [x] 7.2 Wire question submission to retrieval and generation, showing tokens as they arrive, and cancel that keeps partial text and returns focus to the input. Verify with a fake streamer that blocks after two tokens.
- [x] 7.3 Render the finished answer with Glamour and highlight fenced code with Chroma. Verify with a golden file at 80 columns containing a Go block and a wrapped paragraph.
- [x] 7.4 Parse citation markers, drop markers outside the prompt range, and flag the answer as unsupported. Verify with unit tests for valid markers, an invented marker, and an answer with no markers.
- [x] 7.5 Render the citation rail: full for the selected answer, one collapsed line for others, middle-elided paths at 80 columns. Verify with golden files at 80 and 120 columns.
- [x] 7.6 Implement the focus model and keys: tab forward, `esc` back, `j`/`k` between citations, `[`/`]` between answers, `enter` to open. Verify with a scripted sequence that opens citation two, returns to it, and changes the selected answer.
- [x] 7.7 Build the source view for Markdown lines with the cited range marked, and for PDF pages with the page number stated. Verify with golden files for both, including scrolling past the cited range.
- [x] 7.8 Disclose a stale citation by comparing the stored content hash with the file on disk, offering current text or re-index. Verify by editing a cited note after indexing and opening the citation.
- [x] 7.9 Show the status line with folder, file count, chunk count, search mode, and answering model. Verify with a golden file after one answer.
- [x] 7.10 Assemble prompts with the previous two exchanges, and build the retrieval query from the current plus previous question. Verify with a unit test asserting the exact prompt structure for a follow-up question.

## 8. Integration and documentation

- [ ] 8.1 Run the whole tool end to end on a fixture folder with keyword search only: index, ask, open a citation, return. Verify by driving the binary through the scripted key sequence against the fixture folder.
- [ ] 8.2 Run the same flow against a fake local backend serving chat and embeddings, and confirm a merged result list and a rendered answer with processed citations. Verify with the scripted run and its recorded output.
- [ ] 8.3 Write `README.md` covering build with `CGO_ENABLED=0`, first run, model pull command, and the known limits for tables, OCR, and unsupported files. Verify every command in the README runs as written on this machine.
- [ ] 8.4 Build a release binary, then run it in a shell with no local model service, no API key, and a small folder. Verify it indexes and answers with ranked passages and the no-model notice.

### Status of section 8

Tasks 8.1 to 8.4 are implemented but left open, because the verification each
one names has not been run in full.

- **8.1, 8.2, 8.4** ask for the built binary to be driven in a terminal. The
  tests exist (`cmd/idxr/e2e_test.go`, three tests) and are opt-in. They were
  not run during implementation: the session's permission rules blocked
  starting a detached `tmux` session. To close these tasks, run
  `IDXR_E2E=1 go test ./cmd/idxr -v` once in a normal shell; the first run
  records the screens under `cmd/idxr/testdata/`.
- What was verified instead: the same flows run in-process against the real
  Bubble Tea program loop, with terminal key bytes on a pipe
  (`TestProgramKeywordOnly`, `TestProgramLocalBackend` in `internal/tui`, with
  recorded screens in `internal/tui/testdata/program_*.golden`). The release
  build was checked to be statically linked and to refuse to start without a
  terminal, writing nothing.
- **8.3** The README is written. Verified as written on this machine: the
  build command, `./idxr --version`, `./idxr --render-check`,
  `ollama pull nomic-embed-text`, `go test ./...`, and the live-test command.
  Not verified: the three interactive commands (`./idxr ~/notes`, `./idxr`,
  `./idxr --setup`) and `IDXR_E2E=1 go test ./cmd/idxr`, for the reason above.

## Workflow follow-up

- Archive the change after review and after the tasks above are complete.
- Verify the archived spec text matches the implemented behavior.
