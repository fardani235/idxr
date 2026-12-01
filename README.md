# idxr

A single static Go binary that indexes a local folder of Markdown notes and
Portable Document Format (PDF) files and answers questions in a terminal chat,
with numbered citations back to the exact note lines or PDF pages.

The corpus stays on the machine. There is no server, no daemon, no database
service, and no upload.

## What it does

- Indexes one folder of `.md`, `.markdown`, and `.pdf` files into a local SQLite
  file, and updates it incrementally when files change.
- Searches by keyword with SQLite full-text search (FTS5), which needs no setup
  and no network.
- Optionally searches by meaning with a local Ollama embedding model or a remote
  embedding endpoint, and merges both result lists.
- Answers through a local Ollama chat model or an OpenAI-compatible endpoint.
- Numbers every citation, then opens it in a full-screen source view: line
  numbers for Markdown, page numbers for PDF.
- Highlights fenced code blocks inside answers.
- Asks once, on first run, for the folder, the chat backend, and the search
  mode, and keeps each choice reversible.
- Writes its index outside the indexed folder and never modifies your notes.

## Requirements

- Go 1.26 or newer, to build from source.
- `pdftotext` from poppler, for PDF text. Without it, PDF files are reported as
  unreadable and Markdown still works.
- Optional: Ollama on `localhost:11434` for local chat and embeddings, or an
  OpenAI-compatible endpoint and a key.

## Build

The code is not in the repository yet. When the first implementation lands, the
planned build command is:

```sh
CGO_ENABLED=0 go build -o idxr ./cmd/idxr
```

The result is one binary with no runtime to install.

## Status

Early development. The behavior is specified in
`openspec/changes/local-notes-chat/`; the implementation tasks have not been
started.

## Limits

- No optical character recognition (OCR) for scanned PDFs.
- No multi-hop answers across many documents.
- No bundled model. The chat and embedding models run elsewhere.
- PDF tables become plain text and may lose their structure.
