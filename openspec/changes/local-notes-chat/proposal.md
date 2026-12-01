# Proposal

## Why

Personal knowledge sits in a local folder as Markdown notes and PDF papers, and
the only way to query it is `grep` or opening files by hand. Keyword search
finds an exact term, but it cannot answer "what did I decide about pricing in
Q3" when the note says "usage tiers with a floor". The tools that do answer that
question are web services or require a vector database, a server process, and
sending the corpus off the machine.

## What Changes

- A single static Go binary, `idxr`, that indexes one local folder of Markdown
  notes and PDF files and opens a terminal chat over that folder.
- A first-run setup screen that asks for the folder, the chat backend, and the
  search mode, and keeps each choice reversible.
- Text extraction for Markdown and PDF, chunking by document structure, and an
  incremental index in a local SQLite file.
- Keyword search through SQLite full-text search (FTS5, BM25) that works with no
  configuration and no network.
- Optional meaning-based search through local embeddings (Ollama) or a remote
  embedding endpoint, merged with keyword results.
- Chat answers written as prose with numbered citations, each citation bound to
  a file and a line range or PDF page, openable in a full-screen source view.
- Syntax-highlighted code blocks inside answers.
- Optional chat through a local Ollama model or through an OpenAI-compatible API
  key.

Out of scope for this change: agent-style file reading, multi-hop synthesis
across many documents, OCR for scanned PDFs, and any bundled embedding model.

## Capabilities

### New Capabilities

- `corpus-indexing`: extracting text from Markdown and PDF files in a folder,
  splitting the text into citable chunks, storing them in a local SQLite index,
  updating the index incrementally, and reporting files and pages that produced
  no usable text.
- `cited-chat`: the first-run setup flow, choosing a chat backend and a search
  mode, retrieving chunks for a question, generating an answer with citations,
  navigating the citation rail, and opening a cited passage in the source view.

### Modified Capabilities

None. This change introduces the first capabilities in this repository.

## Impact

- New Go module `idxr` and a new `cmd/idxr` entry point. No existing code is
  touched.
- Dependencies: Bubble Tea v2 and Lip Gloss from `charm.land`, `glamour` for
  Markdown rendering, `chroma` for code highlighting, and `modernc.org/sqlite`
  as a pure-Go SQLite driver so the binary builds with `CGO_ENABLED=0`.
- External program: `pdftotext` from poppler is invoked for PDF text. Its
  absence must be reported, not assumed.
- Optional network: the Ollama HTTP API on `localhost:11434`, and any
  OpenAI-compatible endpoint the user configures.
- Local state: an index cache directory outside the indexed folder, and a
  configuration file holding backend choices and, later, a credential
  reference.
