# idxr

A single static Go binary that indexes a local folder of Markdown notes and
Portable Document Format (PDF) files and answers questions in a terminal chat,
with numbered citations back to the exact note lines or PDF pages.

The corpus stays on the machine unless you choose a remote backend. There is no
server, no daemon, no database service, and no upload.

## What it does

- Indexes one folder of `.md`, `.markdown`, and `.pdf` files into a local SQLite
  file, and updates it incrementally when files change.
- Searches by keyword with SQLite full-text search (FTS5), which needs no setup
  and no network.
- Optionally searches by meaning with a local Ollama embedding model or a remote
  embedding endpoint, and merges both result lists.
- Answers through a local Ollama chat model or an OpenAI-compatible endpoint.
  With no model at all, it answers with ranked, cited passages.
- Numbers every citation, then opens it in a full-screen source view: line
  numbers for Markdown, page numbers for PDF.
- Highlights fenced code blocks inside answers.
- Asks once, on first run, for the folder, the chat backend, and the search
  mode, and keeps each choice reversible.
- Writes its index outside the indexed folder and never modifies your notes.

## Requirements

- Go 1.26.11 or newer, to build from source. Earlier 1.26 releases have known
  standard-library vulnerabilities that this program can reach, so `go.mod`
  sets 1.26.11 as the minimum; a `go` command from 1.21 on downloads the right
  toolchain by itself.
- `pdftotext` from poppler, for PDF text. Without it, PDF files are reported as
  unreadable and Markdown still works.
- Optional: Ollama on `localhost:11434` for local chat and embeddings, or an
  OpenAI-compatible endpoint and a key.

## Build

```sh
CGO_ENABLED=0 go build -o idxr ./cmd/idxr
```

The result is one statically linked binary with no runtime to install.

```sh
./idxr --version
```

## First run

```sh
./idxr ~/notes
```

With no configuration, idxr opens a setup screen and indexes nothing until you
confirm. The folder argument is optional; it fills in the folder field. The
screen asks for three things and shows, for each option, whether it is
available on this machine and what it provides:

- **Folder to index.**
- **Chat backend.** None (ranked passages, always available), a local Ollama
  model, or an API key for an OpenAI-compatible endpoint.
- **Search mode.** Keyword (always available), keyword plus meaning with local
  embeddings, or keyword plus meaning with remote embeddings.

When an option needs something that is missing, the screen shows the exact
command to run and does not start until you run it or choose another option.
For meaning-based search with local embeddings, that command is:

```sh
ollama pull nomic-embed-text
```

Run it, then press `ctrl+r` in the setup screen to check again.

Later runs go straight to the chat:

```sh
./idxr
```

The folder is checked for changes at every start. To change a choice, press
`ctrl+s` in the chat, or start with:

```sh
./idxr --setup
```

Changing the chat backend keeps the index. Changing the embedding model marks
the index as needing a rebuild and says so; press `ctrl+r` to rebuild.

If Ollama listens on another local port, set `OLLAMA_HOST` before the first
run, for example `OLLAMA_HOST=127.0.0.1:11500`. Only addresses on this machine
are accepted for the local backend.

## API key

The key for an OpenAI-compatible endpoint is typed into the setup screen and
stored in the operating system keyring (Secret Service on Linux, Keychain on
macOS, Credential Manager on Windows). It is never written to the configuration
file. On a machine without a keyring, set it in the environment instead:

```sh
export IDXR_API_KEY=your-key-here
```

The keyring is read first; the environment variable is the fallback. The
endpoint must use `https`, except for a service on this machine.

A key in the keyring belongs to the endpoint it was entered for. If you change
the endpoint, idxr asks for the key again instead of sending the old one to the
new host. A key in `IDXR_API_KEY` has no such binding: it is sent to whichever
endpoint is configured.

## What leaves the machine

Nothing, with the None or local chat backend and keyword or local-embedding
search. The setup screen states the two cases where text is sent out:

- **API key chat backend:** each question and the passages retrieved for it go
  to the endpoint.
- **Remote embeddings:** the text of every indexed file goes to the endpoint.

idxr only sends data out under a configuration you confirmed in the setup
screen on this machine. If the configuration file is edited by hand, copied
from another machine, or changed by something else so that it sends data
somewhere new, the next start shows the setup screen again and sends nothing
until you confirm.

## Keys

In the chat:

| Key | Action |
| --- | --- |
| `enter` | ask the question |
| `esc` or `ctrl+c` while an answer is being written | stop; the partial text stays |
| `tab` | move focus to the transcript (and from there into the source view) |
| `pgup` / `pgdn`, `up` / `down` | scroll the transcript |
| `ctrl+s` | settings |
| `ctrl+r` | re-index |
| `ctrl+c` | quit |

With the transcript focused:

| Key | Action |
| --- | --- |
| `j` / `k` | next / previous citation |
| `[` / `]` | previous / next answer |
| `enter` | open the selected citation in the source view |
| `esc` | back to the input |

In the source view, `up` / `down` and `pgup` / `pgdn` scroll, `g` returns to
the cited passage, and `esc` goes back to the same citation. If the file
changed after it was indexed, the view says so and shows the passage as it was
indexed; `c` shows the current file text and `r` re-indexes.

## Where things are stored

| What | Where |
| --- | --- |
| Configuration | `config.json` in `idxr/` under the user configuration directory (`~/.config/idxr/` on Linux), mode `0600` |
| Index | one directory per indexed folder in `idxr/` under the user cache directory (`~/.cache/idxr/` on Linux), mode `0700` |
| API key | the operating system keyring |

Nothing is written anywhere else. The index holds a copy of the text of your
notes, which is why it is private to your user. To start over, delete the cache
directory and the configuration file. A folder that contains idxr's own cache
or configuration directory (your whole home directory, for example) is refused,
because idxr never writes inside the folder it indexes.

## Limits

- **PDF tables** become plain text and may lose their structure. Check a figure
  taken from a table against the page.
- **No optical character recognition (OCR).** A scanned PDF, or a page that is
  only an image, has no text to index. Such files and pages are listed in the
  indexing summary with the reason and are never cited.
- **Unsupported files** are skipped silently: only `.md`, `.markdown`, and
  `.pdf` are indexed. Hidden files and directories (names starting with a dot)
  are skipped, and symbolic links are not followed.
- **Size.** A Markdown file above 16 MiB or a PDF above 256 MiB is reported and
  skipped, and so is a file that would split into more than 50,000 passages.
  Markdown must be UTF-8.
- **Very deeply nested answers are shown as plain text.** An answer with more
  than six levels of nested quotes or lists is not passed to the Markdown
  renderer, whose cost explodes with nesting.
- **Keyword search stems English words** (a question with "decide" finds
  "decided"). Other languages match on exact words.
- No multi-hop answers across many documents.
- No bundled model. The chat and embedding models run elsewhere.
- The index is rebuilt when the tool starts or on request; the folder is not
  watched while the tool runs.
- `pdftotext` runs on every PDF in the folder. A PDF from an untrusted source is
  parsed by poppler, so keep poppler up to date. idxr bounds each run in time
  (two minutes), in output (64 MiB), and, on Linux, in memory (4 GiB).

## Security notes

- Text from notes, PDFs, file names, and models is never trusted to be plain
  text. Everything drawn on screen is reduced to text and colour; terminal
  control sequences are removed, including ones a Markdown renderer would
  decode from character references.
- Links in answers are not clickable and images are never loaded.
- Notes are passed to the model as reference text. The model has no tools, so
  a note that contains instructions can at most change the wording of an
  answer. Check a claim against its citation.
- The configuration file is trusted for your choices, not for secrets: it
  cannot name another program's keyring entry or an unrelated environment
  variable as the API key, and a change that sends data somewhere new is shown
  for confirmation first.

## Development

```sh
go test ./...
```

runs the unit tests, the scripted interface tests, and the program-level
end-to-end tests. Two groups of tests are opt-in because of what they need:

```sh
IDXR_LIVE_OLLAMA=1 go test ./internal/llm ./internal/search
```

talks to a running Ollama service, and

```sh
IDXR_E2E=1 go test ./cmd/idxr
```

builds the binary and drives it with a scripted key sequence in a `tmux`
session on a private socket. The screens are recorded under
`cmd/idxr/testdata/`, and each run compares against them; add `-update` to
record them again after an intended change. If `tmux` reports
`File name too long`, the temporary directory path is too long for a socket;
point `tmux` at a short one, for example
`TMUX_TMPDIR=$XDG_RUNTIME_DIR IDXR_E2E=1 go test ./cmd/idxr`.

To check rendering at the current terminal width without starting the chat:

```sh
./idxr --render-check
```

The behavior is specified in `openspec/specs/`; the change that introduced it,
with its design and tasks, is in `openspec/changes/archive/2026-12-02-local-notes-chat/`.
