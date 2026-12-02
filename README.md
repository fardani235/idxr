# idxr

A single static Go binary that indexes a local folder of Markdown notes and
Portable Document Format (PDF) files and answers questions in a terminal chat,
with numbered citations back to the exact note lines or PDF pages. The same
index and answers are available to scripts through two commands that need no
terminal.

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
- Runs without a terminal as `idxr index` and `idxr ask`, with JSON output and
  an exit status for scripts.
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

With `make`:

```sh
make build
```

or directly:

```sh
CGO_ENABLED=0 go build -o idxr ./cmd/idxr
```

The result is one statically linked binary with no runtime to install.
`make release` writes a stripped binary named for the version into `dist/`.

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

## Without a terminal

Two commands index and answer without the chat, for a script, a scheduled
job, an editor, or a container. They use the configuration, the index, and
the search of the chat, and they never change the configuration.

Run the setup screen once first (`./idxr ~/notes`, or `./idxr --setup`). The
commands do not start from defaults: without a saved configuration they exit
with status 1 and say so.

Update the index and print a one-line summary:

```sh
./idxr index
```

```text
Indexed /home/you/notes: 4 files with text, 12 passages (1 read, 5 unchanged, 0 removed), 2 problems.
```

Each file that could not be fully indexed is listed on standard error with
its reason, and the status is still 0. A folder given as the argument, or
with `--folder`, is used for that run only and is not saved:

```sh
./idxr index ~/notes
```

Ask one question. The answer goes to standard output, followed by a blank
line and one line per cited source:

```sh
./idxr ask "what did we decide about pricing"
```

```text
We decided on usage tiers with a floor of twenty dollars a month [1].

[1] pricing.md lines 5-10 Pricing / Decision
```

The question is one argument, so quote it. With no argument it is read from
standard input. An empty question, or one longer than 2000 characters, is a
usage error; standard input is read to at most 64 KiB.

```sh
echo "what did we decide about pricing" | ./idxr ask
```

Put `--` before a question that starts with a dash. `ask` brings the index up
to date first, as the chat does at start. To use the index as it is, and fail
when the folder was never indexed:

```sh
./idxr ask --no-index "what did we decide about pricing"
```

Flags go before the folder or the question. Both commands take `--folder`,
`--json`, and `--quiet`; see `./idxr index --help` and `./idxr ask --help`.
`index` and `ask` are commands only as the first argument, so a folder with
one of those names is opened in the chat as `./idxr ./index`.

### Output for scripts

Standard output carries only the result: the summary, the answer with its
citations, or one JSON document. Progress, warnings, and errors go to standard
error, so standard output is safe to redirect or pipe. `--quiet` silences
progress, not warnings or errors. In the text form, `ask` writes nothing to
standard output unless the status is 0, and never a partial answer.

With `--json`, each command writes exactly one document on one line, also
when it fails:

```sh
./idxr index --json
```

```json
{"version":1,"command":"index","folder":"/home/you/notes","files":4,"passages":12,"total":6,"indexed":1,"unchanged":5,"removed":0,"cancelled":false,"rebuilt":"","warning":"","problems":[{"path":"scan.pdf","status":"no_text","reason":"no text layer: the pages hold no extractable text, and OCR is not supported"}],"error":""}
```

```sh
./idxr ask --json "what did we decide about pricing"
```

```json
{"version":1,"command":"ask","question":"what did we decide about pricing","outcome":"answered","mode":"keyword","answer":"We decided on usage tiers with a floor of twenty dollars a month [1].","model":"llama3.2","citations":[{"number":1,"path":"pricing.md","locator":"lines 5-10","first_line":5,"last_line":10,"page":0,"heading":"Pricing / Decision","text":"## Decision\n\nWe decided on usage tiers with a floor."}],"warnings":[],"error":""}
```

`error` is empty exactly when the status is 0. `outcome` is one of `answered`,
`too_long` (the answer was cut off at the size limit), `no_passages`,
`no_model`, `model_failed`, `model_empty`, `search_failed`, `interrupted`, or
`error` (the command failed before the question was asked). When no answer
was written because there is no chat model or the model failed, `citations`
holds the passages that were found. The keys are stable; `version` changes
only with a breaking change.

A script that needs the citations should read them from the document. In the
text form the answer is the model's own words, which can contain blank lines
and lines that look like citations.

The documents hold the text as it is in your notes. Characters a terminal
would act on are written as `\u` escapes, which a JSON parser reads back
unchanged; the text form has them removed.

### Exit status

| Status | Meaning |
|---|---|
| 0 | the index run finished, or an answer was written |
| 1 | a failure: configuration, folder, index, model, or an unconfirmed remote endpoint |
| 2 | a usage error: unknown flag, missing or empty question, extra argument |
| 3 | `ask` found no passage for the question |
| 130, 143 | interrupted by `SIGINT` or `SIGTERM` (128 plus the signal number) |

An answer cut off at the size limit is status 0 with a warning. With no chat
model configured, `ask` exits 1 whatever the search finds; it also exits 1
when the model fails, returns nothing, or stops part way through an answer.

```sh
./idxr ask --quiet "what did we decide about pricing" > answer.txt || echo "no answer: status $?"
```

An interrupted `index` leaves the index usable: files finished before the
signal are current, the rest keep their previous state, and the next run
completes the work. A second signal ends the program at once.

Runs may overlap, as scheduled jobs do. One run updates an index at a time;
another that starts meanwhile waits for it and then finds the work done.
Questions asked with `--no-index` are not held up.

The safety rules of the chat apply. The commands write nothing inside the
folder, refuse a folder that contains idxr's own cache or configuration
directory, and refuse a configuration that sends data off the machine unless
it was confirmed in the setup screen on this machine for that folder; the
message says to run `./idxr --setup`. The confirmation is stored with the
index, so it is asked for again when a new version of idxr has to rebuild the
index.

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
until you confirm. `idxr index` and `idxr ask` cannot show that screen, so they
stop with status 1 and send nothing. The confirmation is kept per folder: a
run pointed at another folder with `--folder` needs its own.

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
- The same holds for what `idxr index` and `idxr ask` print: control sequences
  are removed from the text form and written as escapes in the JSON form.
- Links in answers are not clickable and images are never loaded.
- Notes are passed to the model as reference text. The model has no tools, so
  a note that contains instructions can at most change the wording of an
  answer. Check a claim against its citation.
- The configuration file is trusted for your choices, not for secrets: it
  cannot name another program's keyring entry or an unrelated environment
  variable as the API key, and a change that sends data somewhere new is shown
  for confirmation first.
- An endpoint that quotes the API key back in an error message does not get
  it onto the screen or into a log: the key is removed from backend errors.

## Development

```sh
go test ./...
```

runs the unit tests, the scripted interface tests, and the program-level
end-to-end tests. It also builds the binary and runs `idxr index` and
`idxr ask` as processes without a terminal, including interruption by a
signal; `go test -short ./...` skips those.

The `Makefile` names the same commands: `make test`, `make test-short`,
`make test-race`, `make e2e`, `make live`, and `make check` for the local
gate (formatting, vet, the full suite, and strict specification validation).
`make fuzz` runs one fuzz target, and `make release` builds the stripped
binary. Run `make help` for the full list.

Two groups of tests are opt-in because of what they need:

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
The non-interactive commands are specified in
`openspec/changes/archive/2026-12-03-headless-commands/`.
