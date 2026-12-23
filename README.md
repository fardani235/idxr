# idxr

A single static Go binary that indexes a local folder of Markdown notes and
Portable Document Format (PDF) files and answers questions in a terminal chat,
with numbered citations back to the exact note lines or PDF pages. The same
index and answers are available to scripts through two commands that need no
terminal, and a third reports what the machine is missing.

The corpus stays on the machine unless you choose a remote backend. There is no
hosted service, no daemon, and no upload, and idxr runs no database service of its
own: its index is a file. The one server it has is the one you start: a
local API on a loopback address, or a Model Context Protocol server on
standard input and output, for an editor or an agent on this machine; see
[The local API and the MCP server](#the-local-api-and-the-mcp-server). The one database it can talk to is a PostgreSQL
server of yours, and only to read its schema; see [PostgreSQL](#postgresql).

Several folders can be kept as named workspaces, such as personal notes, a
work folder, and a project, and switched between without editing anything;
see [Workspaces](#workspaces).

## What it does

- Indexes one folder of `.md`, `.markdown`, `.pdf`, `.txt`, `.html`, `.docx`,
  and `.epub` files into a local SQLite file, and updates it incrementally
  when files change.
- Cites each kind of file by the place its format has: lines of a Markdown
  or text file, a page of a PDF, a heading of an HTML page, a paragraph of a
  Word document, and a chapter of an EPUB; see
  [Document formats](#document-formats).
- Reads scanned PDF pages, and pages that are only an image, by optical
  character recognition (OCR) when `tesseract` and `pdftoppm` are installed,
  so they are searched and cited like any page; see
  [Scanned PDFs and OCR](#scanned-pdfs-and-ocr).
- Searches by keyword with SQLite full-text search (FTS5), which needs no setup
  and no network. The keyword tokenizer is a setting: English stemming, whole
  words of any language, or substrings.
- Optionally searches by meaning with a local Ollama embedding model or a remote
  embedding endpoint, and merges both result lists. The relevance floor of
  that search follows the embedding model, and is a setting.
- Keeps one long section or one file from filling an answer: at most 2
  passages of a section and 3 of a file, with near-duplicates moved behind
  different material.
- Optionally has the chat model order the candidate passages against the
  question before the caps choose the sources, and falls back to the
  search's order when that fails.
- Searches a follow-up question together with the two questions before it,
  so a question that leaves out its subject still finds it.
- Shows the model the whole section a passage sits in when the section is
  short enough, while the citation still names the passage.
- Answers through a local Ollama chat model or an OpenAI-compatible endpoint.
  With no model at all, it answers with ranked, cited passages.
- Fits every prompt to the chat model's context window, keeps part of the
  window for the answer, and shows what each prompt cost.
- Estimates an embedding run before it sends anything: the passages, the
  tokens, the time when it has measured the backend, and the cost when you
  give it a price.
- Numbers every citation, then opens it in a full-screen source view, at the
  section the passage sits in: line numbers for Markdown, page numbers for
  PDF.
- Shows what the index holds as a table of contents: the folders, the files,
  and the sections of each Markdown file, in the chat's contents screen
  (`ctrl+o`) and with `idxr contents`. From a row you open the source or
  start a question about that folder, file, or section.
- Finds the notes related to a cited passage: the nearest passages of other
  files, from the embeddings the index already holds, in the chat's related
  screen (`R` on a citation) and with `idxr related`. No model is asked.
- Takes a citation or an answer out of the chat: opens the cited note in your
  editor at its line, copies a citation as Markdown, and saves an answer with
  its sources to a file, from the chat or with `idxr ask --out`.
- Keeps each conversation of a workspace across restarts, in a private file
  under the state directory: resume one, bookmark an answer or a source,
  export one as Markdown, or delete it, from the chat's history screen or
  with `idxr sessions`; `idxr ask --session` continues one from a script.
- Highlights fenced code blocks inside answers.
- Asks once, on first run, for the folder, the chat backend, and the search
  mode, and keeps each choice reversible.
- Runs without a terminal as `idxr index` and `idxr ask`, with JSON output and
  an exit status for scripts.
- Checks the machine with `idxr doctor`: one report of what is present, what
  is missing, and the command that fixes it.
- Shows, checks, and writes its configuration with `idxr config`, from flags
  and environment variables, for a machine with no terminal.
- Brings a Gmail mailbox into a folder of Markdown and PDF files with
  `idxr mail`, read-only and incrementally, so mail can be indexed and cited
  like notes.
- Keeps a readable local copy of the web pages you cite with `idxr web`, as
  Markdown files in a `Web` folder inside the workspace, so a page can be
  cited beside a note and its text stays when the site changes.
- Keeps a local Markdown copy of the Google Docs you own with `idxr google`,
  in a `Google Docs` folder inside the workspace, and a copy of the PDF files
  you own in Google Drive in a `Drive PDFs` folder beside it, so a document
  or a PDF page can be cited beside a note.
- Keeps a local Markdown description of the schema of a PostgreSQL database
  with `idxr db`, in a `Database` folder inside the workspace, read-only, so
  a table, a view, a function, or a type can be cited beside a note.
- Writes its index outside the indexed folder and never modifies your notes.
  The four places it writes inside a workspace are the `Web` folder of
  `idxr web`, the `Google Docs` and `Drive PDFs` folders of `idxr google`,
  and the `Database` folder of `idxr db`, and only the files it made there.

## Requirements

- Go 1.26.11 or newer, to build from source. Earlier 1.26 releases have known
  standard-library vulnerabilities that this program can reach, so `go.mod`
  sets 1.26.11 as the minimum; a `go` command from 1.21 on downloads the right
  toolchain by itself.
- `pdftotext` from poppler, for PDF text. Without it, PDF files are reported as
  unreadable and Markdown still works.
- Optional: `tesseract` (with its English data) and `pdftoppm` from poppler,
  to read scanned PDF pages by OCR. Without either, such pages have no text,
  as before; `idxr doctor` names what is missing. On Debian and Ubuntu:
  `sudo apt install tesseract-ocr poppler-utils`; on macOS with Homebrew:
  `brew install tesseract poppler`. Scans in another language need that
  language's tesseract pack as well, such as `tesseract-ocr-ind` for
  Indonesian (on macOS, `brew install tesseract-lang` installs them all), and
  the `ocr.language` setting; see [The OCR language](#the-ocr-language).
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
confirm. The folder argument is optional; it fills in the folder field, and
saving makes it the first workspace, named `default`. The screen asks for
three things and shows, for each option, whether it is available on this
machine and what it provides:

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

Once there is a configuration, a folder given on the command line is opened
for that run and is not saved: `./idxr ~/elsewhere` reads the index of that
folder and leaves the workspaces as they are. To keep several folders and
switch between them, press `ctrl+g` in the chat; see [Workspaces](#workspaces).

If Ollama listens on another local port, set `OLLAMA_HOST` before the first
run, for example `OLLAMA_HOST=127.0.0.1:11500`. Only addresses on this machine
are accepted for the local backend.

## Without a terminal

Two commands index and answer without the chat, for a script, a scheduled
job, an editor, or a container. They use the configuration, the index, and
the search of the chat, and they never change the configuration.

Run the setup screen once first (`./idxr ~/notes`, or `./idxr --setup`), or
write the configuration with `./idxr config set`; see
[Configuration](#configuration). The commands do not start from defaults:
without a saved configuration they exit with status 1 and say so.

Update the index and print a one-line summary:

```sh
./idxr index
```

```text
Indexed /home/you/notes: 4 files with text, 12 passages (1 read, 5 unchanged, 0 removed), 2 problems.
```

Each file that could not be fully indexed is listed on standard error with
its reason, and the status is still 0. The commands use the active
workspace; `--workspace NAME` or `IDXR_WORKSPACE` selects another for a run;
see [Workspaces](#workspaces). A folder given as the argument, or with
`--folder`, is used for that run only and is not saved:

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

Before the answer, two lines on standard error name the model and what the
prompt costs; see [The token budget](#the-token-budget):

```text
idxr: asking llama3.2 (local) with 3 passages
idxr: Prompt: about 1,234 of 131,072 tokens; answer reserve 4,096; sources 3 of 3.
```

The pricing note has four sections that match the question. Three of them
are passages of the answer: no more than 3 passages come from one file; see
[How passages are chosen](#how-passages-are-chosen).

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

To keep an answer with its sources, add `--out`. The answer is still written
to standard output; the file is an addition:

```sh
./idxr ask --out answer.md "what did we decide about pricing"
```

The file is Markdown: the question as a heading, the answer, and each cited
source under its own number, with the passage quoted. It is the form the chat
copies and exports; see [Copying and exporting](#copying-and-exporting). The
rules of `--out`:

- The file must be outside the indexed folder, because `ask` writes nothing
  there; only `idxr web`, `idxr google`, and `idxr db` write inside a
  workspace, in their `Web`, `Google Docs`, `Drive PDFs`, and `Database`
  folders. A
  path that leads into the folder, through `..` or a symbolic link, is
  refused with status 2, and the message names the folder.
- A file that exists is refused with status 1. Give `--force` to replace it;
  the old file is replaced in one step, after the answer is complete. A
  symbolic link at that name is never written through: it counts as a file
  that exists, and `--force` replaces the link, not what it points at.
- Both are checked before the index is updated and before the model is
  asked, so a run that cannot keep its answer reads and sends nothing.
- A leading `~` is your home directory. `--out -` is a usage error: the flag
  names a file and does not write to standard output. So are an empty
  `--out`, a path that ends with `/` or names a directory, a pipe, or a
  device, and `--force` without `--out`.
- With `--json` the JSON document goes to standard output as always, with
  the same keys, and the Markdown goes to the file.
- Only a whole answer is written. A question that ends without one writes no
  file and keeps its status, and an answer that was cut off at the size limit
  is printed and not saved.
- When the file cannot be written, the answer is still printed, the message
  (and the `error` of the document) says why, and the status is 1.
- The file has mode `0600`, and a directory that has to be created has mode
  `0700`.

```sh
./idxr ask --out answer.md --force "what did we decide about pricing"
```

Flags go before the folder or the question. Both commands take `--workspace`,
`--folder`, `--json`, and `--quiet`, and `ask` takes `--out` and `--force`;
see `./idxr index --help` and `./idxr ask --help`. `--workspace` and a
folder together are a usage error, because each names the corpus.
`index`, `ask`, `doctor`, `config`, `mail`, `workspace`, `contents`,
`related`, and
`watch` are commands only as the first argument, so a folder with one of those names is
opened in the chat as `./idxr ./index`, `./idxr ./workspace`,
`./idxr ./contents`, or `./idxr ./related`.

### Output for scripts

Standard output carries only the result: the summary, the answer with its
citations, the watch event lines, or one JSON document. Progress, warnings,
and errors go to standard error, so standard output is safe to redirect or
pipe. `--quiet` silences progress, not results, warnings, or errors. The
embedding estimate is a result: a run that is about to embed writes it to
standard error with `--quiet` too. In the text form, `ask` writes nothing to
standard output unless the status is 0, and never a partial answer.

With `--json`, each command except `watch` writes exactly one document on one
line, also when it fails; `watch` writes one JSON object per event on its own
line, as described under [Watching a folder](#watching-a-folder):

```sh
./idxr index --json
```

```json
{"version":1,"command":"index","folder":"/home/you/notes","files":4,"passages":12,"total":6,"indexed":1,"unchanged":5,"removed":0,"cancelled":false,"rebuilt":"","warning":"","problems":[{"path":"scan.pdf","status":"no_text","reason":"no text layer: the pages hold no extractable text, and OCR is unavailable: tesseract is not installed"}],"error":"","index_bytes":53248,"vector_bytes":0,"maintained":false,"vector_index":"none","vector_index_bytes":0,"vector_build_ms":0,"tokenizer":"english","keyword_rebuilt":false,"embedding":null}
```

`index_bytes` and `vector_bytes` are the size of the index and of the stored
embeddings in bytes, measured after the run. `maintained` says the run was
large enough for the index to be tidied afterwards. `rebuilt` is empty, or
the reason every file was read again; see
[The index over time](#the-index-over-time). `vector_index` is how
meaning-based search finds its passages after the run: `none` when the index
holds no embeddings, `memory`, `exact`, or `ivf`. `vector_index_bytes`
estimates the memory one question needs for it, and `vector_build_ms` is how
long this run took to build the approximate index, zero when it built none;
see [Meaning-based search in a large folder](#meaning-based-search-in-a-large-folder).
`tokenizer` is the keyword tokenizer the run was asked for, and
`keyword_rebuilt` says this run rebuilt the keyword index for a changed
tokenizer; see [The keyword tokenizer](#the-keyword-tokenizer). `tokenizer`
is empty only when the index could not be opened, so no run started.

`embedding` is the estimate the run made before its first embedding request;
see [The embedding estimate](#the-embedding-estimate). It is `null` when the
run embedded nothing: search is by keyword, or every passage already had an
embedding. Otherwise it is an object with six keys: `passages` and `tokens`
are what the run set out to embed, `seconds` is the expected time and 0 when
it is not known,
`cost_usd` is the expected cost in US dollars, rounded to six decimal places,
`price_per_million` is the price it was computed from, and `remote` says
whether the passages are sent to the API endpoint. `cost_usd` and
`price_per_million` are both 0 when no cost is shown: the embedding backend
is local, or no price is set. All of them are estimates. A run that was
interrupted, or whose backend failed, still carries what it set out to embed.

```sh
./idxr ask --json "what did we decide about pricing"
```

```json
{"version":1,"command":"ask","question":"what did we decide about pricing","outcome":"answered","mode":"keyword","answer":"We decided on usage tiers with a floor of twenty dollars a month [1].","model":"llama3.2","citations":[{"number":1,"path":"pricing.md","locator":"lines 5-10","first_line":5,"last_line":10,"page":0,"heading":"Pricing / Decision","text":"## Decision\n\nWe decided on usage tiers with a floor."}],"prompt_tokens":287,"context_tokens":131072,"answer_tokens":4096,"sources_used":1,"sources_dropped":0,"reranked":false,"rerank_notice":"","filters":{"folder":[],"file":[],"kind":[],"heading":[],"section":[],"after":"","before":""},"session":"","warnings":[],"error":""}
```

`error` is empty exactly when the status is 0. `outcome` is one of `answered`,
`too_long` (the answer was cut off at the size limit), `no_passages`,
`no_room` (passages were found and the model's context window holds none of
them), `no_model`, `model_failed`, `model_empty`, `search_failed`,
`interrupted`, or `error` (the command failed before the question was asked).
When no answer was written because there is no chat model or the model
failed, `citations` holds the passages that were in the prompt (or every
passage found, when no prompt was built). The keys are stable;
`version` changes only with a breaking change.

`session` is the id of the stored conversation the exchange was added to,
and `""` for a run without `--session`; see [Sessions](#sessions). When the
answer was written and the exchange could not be saved, `outcome` is still
`answered`, `error` names the cause, and the status is 1.

The document carries the prompt cost; see
[The token budget](#the-token-budget). `prompt_tokens` is the size of the
prompt, `context_tokens` the model's context window, and `answer_tokens` the
part of the window kept for the answer, which is also the limit the model is
asked to stop at. The token counts are estimates, counted high on purpose,
not the model's own. `sources_used` is the number of passages in the prompt
and `sources_dropped` the number the search returned and the prompt had no
room for. It counts the token budget's drops and nothing else: a passage
that was set aside because its section or its file already had its share
was never returned by the search, and is not counted. `citations` only ever
holds passages that were in the prompt. All five
are 0 when there is no passage, no chat model, or a failure before the
question was asked. The `no_room` outcome sends no prompt, but its budget
keys are still set: `context_tokens`, `answer_tokens`, and `prompt_tokens`
describe the window and the fixed parts, and `sources_dropped` counts the
passages that did not fit.

`reranked` and `rerank_notice` say what the optional re-ranking call did; see
[How passages are chosen](#how-passages-are-chosen). `reranked` is `true`
when the call ran and returned an order, whether or not that order differs
from the search's. `rerank_notice` is empty then, and also when re-ranking
is off, when there is no chat model, and when fewer than two passages were
found. Otherwise it is the reason the call did not order the passages, one
of three codes: `timeout`, `failed`, or `unreadable`. The answer is then
written from the sources the search chose, in its order, the status is
whatever the answer earns, and `warnings` holds one sentence about it. Both
keys are in every `ask` document.

When secret values were replaced in the passages sent to a chat model that
is not on this machine, `warnings` holds the sentence that says how many,
whatever the `outcome` is; see [Secret redaction](#secret-redaction). The
`citations` are local and hold each passage as the index has it.

`filters` holds the [filters](#narrowing-a-question) the question applied,
as applied: `folder`, `kind`, and `heading` are lists, with `kind:md` written
as `markdown` and `kind:txt` as `text`, and `after` and `before` are
`YYYY-MM-DD` dates. A list is
`[]` and a date `""` when the question set none, and every one is empty for a
question without filters or one that was refused. `question` is the question
as typed, filters included.

A citation is the passage, also when the model was shown the whole section
around it: `locator`, `first_line`, `last_line`, `page`, `heading`, and
`text` are the passage's own. The `locator` is written for the kind of the
file, as in [Document formats](#document-formats), and the numbers are the
ones it is written from: `first_line` and `last_line` are lines of a
Markdown or text file, lines of the canonical text of an HTML page, and the
paragraph number of a Word document; `page` is the page of a PDF and the
chapter of an EPUB, and 0 otherwise. The `heading` of an HTML passage is in
its `locator` too.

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
| 3 | `ask` found no passage for the question, or the model's context window has no room for one |
| 130, 143 | interrupted by `SIGINT` or `SIGTERM` (128 plus the signal number) |

The two cases of status 3 differ in the document's `outcome`: `no_passages`
and `no_room`. An answer cut off at the size limit is status 0 with a warning.
With no chat model configured, `ask` exits 1 whatever the search finds; it
also exits 1 when the model fails, returns nothing, or stops part way through
an answer.

```sh
./idxr ask --quiet "what did we decide about pricing" > answer.txt || echo "no answer: status $?"
```

An interrupted `index` leaves the index usable: files finished before the
signal are current, the rest keep their previous state, and the next run
completes the work. A second signal ends the program at once.

Runs may overlap, as scheduled jobs do. One run updates an index at a time;
another that starts meanwhile waits for it and then finds the work done.
Questions asked with `--no-index` are not held up.

`ask` can continue a stored conversation with `--session`, and a third
command, `idxr sessions`, lists, shows, exports, and deletes the stored
conversations; see [Sessions](#sessions). A fourth, `idxr web`, keeps local
copies of web pages in the workspace; see [Web pages](#web-pages). Without `--session`, `ask` writes
nothing to the session store. A fifth, `idxr cache`, lists the indexes in
the cache and removes one; see [The index cache](#the-index-cache). A sixth,
`idxr google`, keeps local copies of the Google Docs and the Drive PDFs you
own in the workspace; see [Google Docs](#google-docs). A seventh, `idxr contents`,
prints the folders, files, and sections of the index and only reads it; see
[Contents](#contents). An eighth, `idxr db`, keeps a local description of
the schema of a PostgreSQL database in the workspace; see
[PostgreSQL](#postgresql). A ninth, `idxr watch`, keeps the index up to date
while the folder is edited; see [Watching a folder](#watching-a-folder). A
tenth, `idxr related`, prints the notes related to one stored passage and
only reads the index; see [Related notes](#related-notes).

The safety rules of the chat apply. `index`, `ask`, and `watch` write nothing inside
the folder, refuse a folder that contains idxr's own cache, configuration, or
state directory, and refuse a configuration that sends data off the machine unless
it was confirmed in the setup screen on this machine for that folder; the
message says to run `./idxr --setup`. The confirmation is stored with the
index, so it is asked for again when a new version of idxr has to rebuild the
index.

Three commands are the exception to both rules, and only as far as they
need. `idxr web` writes inside the workspace's folder, in the `Web` folder
it manages and nowhere else, `idxr google` in the `Google Docs` and
`Drive PDFs` folders it manages and nowhere else, and `idxr db` in the `Database` folder it manages
and nowhere else. Each runs under a configuration whose remote model was
not confirmed, because it sends no note to a model and opens no index; see
[Web pages](#web-pages), [Google Docs](#google-docs), and
[PostgreSQL](#postgresql).

`idxr cache` reads no configuration at all and applies no folder rule,
because it names an index and not a folder to read: the folder may be gone.
It writes only when it removes an entry, and then only in the cache; see
[The index cache](#the-index-cache).

## Watching a folder

`idxr watch` keeps the index of a workspace up to date while its folder is
edited, so a question in the chat or from `idxr ask` does not wait for an
index run first. It runs until it is stopped:

```sh
./idxr watch
```

```text
idxr: watching /home/you/notes; press ctrl+c to stop
idxr: Indexed /home/you/notes: 4 files with text, 12 passages (0 read, 6 unchanged, 0 removed), 2 problems.
```

It selects the folder as `idxr index` does: the active workspace, another
with `--workspace NAME` or `IDXR_WORKSPACE`, or a folder for this run as the
argument, with `--folder`, or in `IDXR_FOLDER`, which is not saved. It takes
`--json` and `--quiet` as well. It applies the same checks before it watches
anything: a missing configuration or workspace, an unusable folder, and a
configuration that sends data off the machine without a confirmation all
exit with status 1, and nothing is indexed or sent. The configuration is
read once; restart watch to use a changed one.

- **When it runs.** One incremental index when it starts, then one after
  each burst of changes to `.md`, `.markdown`, `.pdf`, `.txt`, `.html`,
  `.docx`, and `.epub` files, once no change has come for half a second. Changes made during a run cause one
  more run after it; two runs never happen at the same time. A run reads
  only the files that changed and drops those that are gone, as
  `idxr index` does.
- **What it watches.** The folder and its subfolders, with the change
  notifications of the system: inotify on Linux, kqueue on macOS and the
  BSDs, and `ReadDirectoryChangesW` on Windows. Hidden entries, those whose
  name starts with a dot, are not watched, and symbolic links are not
  followed, as in the index. A folder created later is watched, and one
  removed or renamed is no longer watched.
- **The scan every 5 minutes.** A full incremental run also happens when 5
  minutes have passed without one, so a change the system did not report
  is still picked up. Where changes cannot be watched at all, or a folder
  cannot be watched (Linux limits the number of watches with
  `fs.inotify.max_user_watches`), watch says so on standard error and goes
  on with that scan.
- **The write lock.** Each run takes the index's write lock while it
  writes, as `idxr index` does, and waits for another run that holds it.
  An idle watch holds no lock, so `idxr index`, `idxr ask`, and the chat run
  alongside it. Stop watch before removing its index with
  `idxr cache remove`: it keeps the index open while it runs. Where there is
  no advisory file lock, on Windows, two runs at once can fail with a busy
  database; neither damages the index.
- **Failures.** A run that fails, because the model service is down for
  example, is reported, and watch goes on and tries again at the next
  change or scan.

Everything a person reads goes to standard error: the start line, each run's
summary, warnings, problems, failures, and the stop line. Standard output
stays empty, except with `--json`, which writes one JSON object per line:

```sh
./idxr watch --json
```

```json
{"version":1,"command":"watch","event":"ready","folder":"/home/you/notes","error":""}
```

```json
{"version":1,"command":"watch","folder":"/home/you/notes","files":4,"passages":12,"total":6,"indexed":0,"unchanged":6,"removed":0,"cancelled":false,"rebuilt":"","warning":"","problems":[],"error":"","index_bytes":81920,"vector_bytes":0,"maintained":false,"vector_index":"none","vector_index_bytes":0,"vector_build_ms":0,"tokenizer":"english","keyword_rebuilt":false,"embedding":null,"event":"run"}
```

```json
{"version":1,"command":"watch","event":"stopped","folder":"/home/you/notes","error":""}
```

`ready` comes once watching has started and before the first run. `run`
follows each run, with the keys of the `idxr index --json` document, and a
non-empty `error` when the run failed. `error` is a failure before watching
starts, followed by status 1, or a usage error, followed by status 2.
`stopped` comes last. `--quiet` leaves out the start line and the progress
lines, not the summaries, warnings, or problems.

`ctrl+c` or `SIGTERM` cancels the active run, which leaves the previous index
in use; the cancelled run is reported, with `"cancelled":true` and an `error`
in its `run` event, before `stopped`, and watch exits with 130 or 143. A
second signal ends it at once. watch is not a service: run it in a terminal,
or under the tool you use to keep processes running.

## The local API and the MCP server

Two commands keep running and answer requests, so an editor, a script, or an
agent on this machine can ask questions and read citations without a terminal.
`idxr serve` is an HTTP server on a loopback address. `idxr mcp` is a Model
Context Protocol (MCP) server on standard input and standard output. Both are
thin layers over one core, the code the commands and the chat already use, so
a request is refused, answered, and bounded the same way whichever of the two
received it.

```sh
./idxr serve
```

```text
idxr: Listening on http://127.0.0.1:43210. The token is in /home/you/.local/state/idxr/api.token.
```

That line goes to standard error, and nothing ever goes to standard output.
`serve` stays in the foreground until `ctrl+c` or `SIGTERM`, then cancels the
index runs it started, closes what it has open, and exits with 130 or 143. It
is not a service: run it in a terminal, or under the tool you use to keep
processes running.

| Flag | Meaning |
| --- | --- |
| `--listen ADDR` | the address to listen on, `127.0.0.1:0` by default; port 0 lets the system choose a free port |
| `--workspace NAME` | the workspace a request that names none uses, instead of the active one; `IDXR_WORKSPACE` does the same |
| `--token-file PATH` | the token file, instead of `api.token` under the state directory |

### What the server accepts

- **A loopback address only.** `--listen` takes `127.0.0.1`, `[::1]`, or a host
  name whose every address is one of those two. `0.0.0.0`, `[::]`, a public
  address, and another loopback address such as `127.0.0.2` are refused, and
  so is a name that resolves to anything else; nothing is bound.
- **The Host header of this server.** A request is answered only when its
  `Host` is `127.0.0.1`, `localhost`, or `[::1]` with the port the server
  printed. A page in a browser that points a name of its own at 127.0.0.1
  sends that name, and is refused before anything else is looked at. The
  server sends no cross-origin header and answers no preflight request, so a
  page cannot read a response.
- **The token.** Every request except `GET /v1/health` carries
  `Authorization: Bearer TOKEN`. The token is in the token file. The first
  start creates it: 32 random bytes written as base64url, with no newline,
  mode `0600`, in a directory made mode `0700`. A file that exists is used as
  it is and never rewritten; it must be a regular file, not a link, that only
  you can read and write, holding one token with no white space. The server
  prints the path and never the value. To rotate the token, stop the server,
  delete the file, and start it again. The token file may not be inside the
  folder of a workspace.
- **A workspace, never a folder.** A request uses the active workspace, or
  the one `--workspace` names, and may name another: `"workspace"` in the body
  of a `POST`, `?workspace=NAME` on a `GET`. A `folder` in a body or a query is
  refused, and `IDXR_FOLDER` is not read: a folder for one request is not a
  workspace.

The token protects the socket, and nothing more. A configuration that sends
data off this machine must have been confirmed in the setup screen for the
folder, exactly as for the commands; see
[A configuration that sends data out](#a-configuration-that-sends-data-out).
`ask`, `search`, and starting an index run are then refused with `403
forbidden_egress` and the sentence that says to run `idxr --setup` in a
terminal, before a missing index is reported and before anything is sent. No
request records that confirmation. The requests that only read local state,
and the doctor report, are not refused.

Both servers refuse to start when the state directory is inside the folder
of a workspace.

### The HTTP API

The API is under `/v1`, in JSON. A breaking change would move it to `/v2`; a
new key in a document is not one.

```sh
curl -s http://127.0.0.1:43210/v1/health
```

```json
{"status":"ok","api":"1","version":"dev"}
```

```sh
curl -s http://127.0.0.1:43210/v1/ask \
  -H "Authorization: Bearer $(cat ~/.local/state/idxr/api.token)" \
  -d '{"question":"what is the pricing floor?"}'
```

```json
{"version":1,"command":"ask","question":"what is the pricing floor?","outcome":"answered","mode":"keyword","answer":"The floor is twenty dollars [1].","model":"qwen2.5-coder:3b","citations":[{"number":1,"path":"pricing.md","locator":"lines 1-4","first_line":1,"last_line":4,"page":0,"heading":"Pricing","text":"# Pricing\n\nEvery account pays a floor of twenty dollars a month.\n","kind":"markdown","char_start":0,"char_end":62}],"prompt_tokens":521,"context_tokens":8192,"answer_tokens":2048,"sources_used":1,"sources_dropped":0,"reranked":false,"rerank_notice":"","filters":{"folder":[],"file":[],"kind":[],"heading":[],"section":[],"after":"","before":""},"session":"","session_saved":false,"warnings":[],"error":""}
```

| Method and path | Request | Response |
| --- | --- | --- |
| `GET /v1/health` | no token | `status`, `api`, and the build `version` |
| `GET /v1/workspaces` | | `active`, `default` (the workspace a request that names none uses), and `workspaces`, each with `name` and `folder` and nothing else: a workspace's own search and OCR settings are not listed |
| `GET /v1/contents` | `?workspace=` | the document of `idxr contents --json`: `version`, `command`, `ok`, `workspace`, `folder`, `error`, and `nodes`, the whole tree of folders, files, and Markdown sections. The index is read as it is; no model is opened and nothing is sent |
| `GET /v1/models` | | `chat` and `embedding`, each null or `backend`, `model`, and `key_present`; `chat` also has `context_tokens` and `context_source` (`setting`, `known_model`, or `unknown`). These are the global models: the file's top-level settings under the environment, without any workspace's own settings. No key value, and no model service is asked |
| `GET /v1/filters` | | `filters`, the seven filter names, and `kinds`, the values of a `kind:` filter |
| `POST /v1/search` | `question`, `workspace` | `mode`, `notice`, `filters`, `hits`, and `dropped`: the passages of copies of a better-ranked file and those over the section and file caps, in rank order. No chat model is called and nothing is stored |
| `POST /v1/citation` | `path`, and one or more of `kind`, `heading`, `first_line`, `last_line`, `page`, `char_start`, `char_end`; `workspace` | the one stored passage that matches: those fields, `locator`, and `text` |
| `POST /v1/related` | `path`, and one or more of `kind`, `heading`, `first_line`, `last_line`, `page`, `char_start`, `char_end`; `workspace` | the document of `idxr related --json`: `version`, `command`, `ok`, `workspace`, `mode`, `notice`, `error`, `source`, the passage that matches, and `related`, the best passage of each of at most six other files, numbered in rank order. The index is read as it is; no model is opened, nothing is embedded, and nothing is sent |
| `POST /v1/ask` | `question`, `workspace`, `session`, `stream` | the document of `idxr ask --json`, plus `session_saved`; its citations also carry `kind`, `char_start`, and `char_end` |
| `POST /v1/estimate` | `workspace` | the embedding estimate of the next index run: `passages`, `tokens`, `seconds`, `cost_usd`, `price_per_million`, `remote` |
| `GET /v1/doctor` | `?workspace=` | the document of `idxr doctor --json`, with status 200 whatever the checks say |
| `POST /v1/index` | `workspace` | `202` with `workspace` and `started`; `409` while a run is active for the workspace |
| `GET /v1/index/status` | `?workspace=` | `workspace`, `last_indexed_at`, `active`, `phase`, `done`, `total`, `path`, `plan`, `other_process` |
| `GET /v1/index/events` | `?workspace=` | server-sent events of the active run: `progress`, then `done` |
| `POST /v1/index/cancel` | `workspace` | `202` with `workspace` and `"cancelled":true`; `404` when this server runs none |
| `GET /v1/sessions` | `?workspace=`, or `?all=true` | `sessions`, as `idxr sessions list --json` |
| `GET /v1/sessions/ID` | | `session` and `exchanges`, as `idxr sessions show --json`; each exchange also has `exchange`, its sequence number |
| `GET /v1/sessions/ID/markdown` | | the conversation as `text/markdown`. No file is written |
| `DELETE /v1/sessions/ID` | | `204`. The exchanges and bookmarks are removed, and nothing else |
| `GET /v1/bookmarks` | `?workspace=` | `bookmarks`, each with `session`, `exchange`, `citation`, `at`, `question`, `answer`, `body`, and `source` for a cited source |
| `POST /v1/bookmarks` | `session`, `exchange`, `citation` | `201` with the bookmark when it was added, `200` with `"removed":true` when it was removed |
| `DELETE /v1/bookmarks/SESSION/EXCHANGE/CITATION` | | `204`, or `404` |

A hit, a dropped passage, and a citation carry every field that places a
passage: `path`, `kind`, `heading`, `first_line`, `last_line`, `page`,
`char_start`, `char_end`, and `locator`, the same place in words. Send those
fields back to `POST /v1/citation` to read the passage again; a locator is
never parsed or guessed. Exactly one stored passage must match: none is
`404`, and more than one is `400`, asking for more fields. A time in a
document the API adds is RFC 3339 in UTC; the embedded command documents keep
their own.

**Contents.** `GET /v1/contents` is the table of contents of a workspace's
index, the document `idxr contents --json` writes, key for key; see
[The contents command](#the-contents-command) for its nodes. `nodes` is
always the whole tree, and it and every `children` are lists, also when
empty. An agent reads it to learn which folders, files, and headings there
are before it searches: a file's `path` is the value of a `file:` filter, a
folder's of `folder:`, and a section's `heading` of `section:`. It only reads
the index: it runs no indexing, opens no model, sends nothing, and is not
refused for a configuration that was not confirmed. A failure is an error
document with its status, never a `200` with `"ok":false`: `404 no_index`
for no index, one that was never filled, or one of an older idxr; `409
conflict` for a write-ahead log pending, an index of a newer idxr, or an
index a run wrote while it was read, which is worth trying again.

**Related.** `POST /v1/related` finds the notes related to one stored
passage, named by the fields `POST /v1/citation` takes, and returns the
document `idxr related --json` writes, key for key; see
[Related notes](#related-notes) for how they are ranked. `source` is the
passage the fields name. `related` is a list, also when empty, of the best
passage of each related file, best first: each has `number`, from 1, and the
fields of a passage with its `text`, and no `score`. No passage of the cited
file is among them. `mode` is `meaning` when the stored embeddings ranked
them and `keyword` when the words of the passage did, and `notice` then says
why. It only reads the index: it runs no indexing, opens no model, embeds
nothing, sends nothing, and is not refused for a configuration that was not
confirmed. A failure is an error document with its status, never a `200`
with `"ok":false`: `400 bad_request` for a missing path, no locator field, a
field that cannot be used, or more than one matching passage; `404
not_found` for no matching passage or an unknown workspace; `404 no_index`
for no index, one that was never filled, or one of an older idxr; `409
conflict` for a write-ahead log pending, an index of a newer idxr, or an
index a run wrote while it was read, which is worth trying again.

**Ask.** `POST /v1/ask` never indexes. It answers from the index as it is,
even when the folder has changed since, and a workspace with no index is `404
no_index`: a request must not start a long embedding run by surprise.
`GET /v1/index/status` says when the last run completed, and `POST /v1/index`
starts one. Without `session` nothing is stored. With the id of a stored
session of the workspace, the conversation is continued as `idxr ask
--session` continues it, and the exchange is added whatever it ended as;
`"session":"new"` starts a conversation, and the response carries its id;
an error after the exchange was stored carries it too, as `session` in its
`details`.
When the exchange cannot be saved, the answer is still returned, with
`"session_saved":false` and a warning. The outcomes `answered`,
`no_passages`, `no_model`, `no_room`, `model_empty`, and `too_long` are status
200 with the document; so is `model_failed` when the model failed after it
wrote text, which is then in `answer`. A model that fails before any text is
`503`.

With `"stream":true` the response is `text/event-stream`:

```text
event: retrieved
data: {"mode":"keyword","notice":"","filters":{...},"hits":[{"number":1,"path":"pricing.md",...}],"dropped":[],"budget_dropped":[]}

event: token
data: {"text":"The floor is "}

event: done
data: {"version":1,"command":"ask","outcome":"answered","answer":"The floor is twenty dollars [1].",...,"session":"","session_saved":false,"partial":false,"note":""}
```

`retrieved` is the search document: `hits` are the numbered passages in the
prompt, `dropped` the passages of copies of a better-ranked file and the
ones the section and file caps set aside, and `budget_dropped` the ones the
token budget left out. An outcome without an
answer sends `retrieved` and then `done`. A failure before the first token is
one `error` event with the error document, and the stream ends; an error
before the stream starts is an ordinary error response. After tokens, an
error or the size limit keeps the text that was sent: `done` says
`"outcome":"answered"`, `"partial":true`, and why in `note`. Closing the
connection stops the answer; the partial answer is stored only when the
request named a session.

**Index.** One run is active for a workspace at a time. The run belongs to the
server, not to the request that started it: it goes on until it finishes, is
cancelled, or the server stops. The status opens no index. `last_indexed_at`
is when the last run completed, `""` before any, and it is kept through a run
that fails or is cancelled. `other_process` is `"write"` while another `idxr`
process is writing the index and `"open"` while one is opening it; such a run
is not this server's, and cannot be cancelled here. A `progress` event has
`phase` (`files`, `ocr`, `embed`, `ivf`, or `maintain`), `done`, `total`,
`path`, and `plan`, the embedding estimate or null; one is sent at once when
the phase changes, and otherwise at most every 200 milliseconds. `done` is the
document of `idxr index --json` plus `workspace`. Closing the stream ends the
stream, not the run.

An error is a status and one document:

```json
{"error":{"code":"no_index","message":"The workspace default has no index. Run idxr index, or POST /v1/index.","details":{"workspace":"default"}}}
```

| Code | Status | Meaning |
| --- | --- | --- |
| `bad_request` | 400 | the body is not one JSON object of known fields, a field is missing or out of range, a filter is invalid, a locator matches more than one passage, or the session belongs to another workspace |
| `unauthorized` | 401 | the token is missing or wrong |
| `forbidden_egress` | 403 | the configuration sends data off the machine and was not confirmed for the folder |
| `not_found` | 404 | no such workspace, session, bookmark, passage, or active run |
| `no_index` | 404 | the workspace has no index |
| `conflict` | 409 | an index run is active, or the index has a write-ahead log pending, was written by a newer idxr, or was written while it was read |
| `busy` | 429 | four questions are being answered; `Retry-After` says when to try again |
| `internal` | 500 | a store or index failure that is not the caller's, or the server is stopping |
| `model_unavailable` | 503 | the chat model failed before it wrote any text |
| `timeout` | 504 | the question passed its time limit |

A body is at most 64 KiB. A question is 1 to 2000 characters after it is
cleaned, as for `idxr ask`. Four questions are answered at once; a fifth waits
one second for a place and is then `429`. A question takes at most ten
minutes. An embedding backend that fails is not an error: a search falls back
to keyword search with a `notice`.

After its first line, `serve` writes one line per request to standard error:

```text
idxr: POST /v1/ask 200 1.412s workspace=default in=44 out=1187
```

The method, the path, the status, the duration, the workspace, and the bytes
read and written. It holds no question, answer, or passage, no header, and no
token.

### The MCP server

```sh
./idxr mcp
```

An agent or an editor starts it and speaks JSON-RPC to it, one message per
line. Standard output carries protocol messages only; one line per tool call
goes to standard error. It runs until standard input ends, and exits with 0,
or until it is interrupted, and exits with 130 or 143; either way it cancels
the index runs it started. It takes `--workspace NAME`, as `serve` does.

```json
{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"example","version":"1"}}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"filters","arguments":{}}}
```

```json
{"jsonrpc":"2.0","id":1,"result":{"capabilities":{"tools":{}},"instructions":"One corpus is one workspace: ...","protocolVersion":"2025-06-18","serverInfo":{"name":"idxr","version":"dev"}}}
{"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":"{\"filters\":[...],\"kinds\":[...]}"}],"structuredContent":{"filters":["folder","file","kind","heading","section","after","before"],"kinds":["markdown","md","pdf","text","txt","html","docx","epub"]},"isError":false}}
```

The server offers tools and nothing else: no resources and no prompts. Each
of its eighteen tools is one operation of the core, has an input and an output
schema, and returns its document as `structuredContent`; `ask` and `search`
also return the answer or the passages as text, with the numbered sources, as
a person reads them.
`contents` returns the document of `GET /v1/contents`, the whole tree, so an
agent can see the folders, files, and headings of a workspace before it
searches.
`related` returns the document of `POST /v1/related` and, as text, each
related path with its locator and section, or the sentence that none were
found.

| Tool | Input | Reads only | Reaches outside |
| --- | --- | --- | --- |
| `workspaces` | | yes | no |
| `contents` | `workspace` | yes | no |
| `search` | `question`, `workspace` | yes | when the embedding model is remote |
| `ask` | `question`, `workspace`, `session` | no | yes |
| `citation` | `path`, locator fields, `workspace` | yes | no |
| `related` | `path`, locator fields, `workspace` | yes | no |
| `index_status` | `workspace` | yes | no |
| `index_start` | `workspace` | no | when the embedding model is remote |
| `index_cancel` | `workspace` | no | no |
| `sessions` | `workspace`, `all` | yes | no |
| `session_get` | `id` | yes | no |
| `session_delete` | `id` | no, destructive | no |
| `bookmarks` | `workspace` | yes | no |
| `bookmark_toggle` | `session`, `exchange`, `citation` | no | no |
| `doctor` | `workspace` | yes | yes: it may ask a confirmed remote endpoint for its model list |
| `models` | | yes | no |
| `filters` | | yes | no |
| `estimate` | `workspace` | yes | no |

The columns are the tool annotations: `readOnlyHint`, `destructiveHint`
(`session_delete` only, which asks nothing: a client asks its user), and
`openWorldHint`. `idempotentHint` is true for the tools that only read.

A request for a workspace, over HTTP or as a tool call, runs with that
workspace's effective settings: the global ones with the workspace's own
search and OCR settings over them, and the environment over both; see
[Workspace settings](#workspace-settings). That is the workspace the request
names, else the one the server was started with, else the active one, and it
holds for `search`, `ask`, `related`, `index`, `estimate`, and `doctor`, and
for the confirmation of what leaves the machine: a workspace that turns remote
embeddings on is refused until it is confirmed for its folder, and one that
turns them off under global settings that send needs none. `models` and
`workspaces` stay global views: `models` names the global models, and
`workspaces` lists names and folders only. An annotation belongs to a tool,
not to a call, so `openWorldHint` of `search` and `index_start` is true when
the global settings or the effective settings of any workspace embed with
the API endpoint.

`ask` returns the whole answer: a tool result has no token stream, and a
client that wants one uses the HTTP stream. `index_start` returns at once.
When the call carries a progress token, `notifications/progress` follow until
the run ends: `progress` is the steps done, `total` the steps of the phase,
and `message` is JSON with `phase`, `path`, and `plan`; the last one has
`"phase":"done"` and `"cancelled"`, true or false.

A refusal or a failure of a tool is a tool result with `"isError":true` and a
sentence that names the cause: arguments a tool does not take, a workspace
with no index, a session that is not there, a configuration that was not
confirmed, with the sentence that says to run `idxr --setup`. A message that
is not a request, a method the server does not have, and a tool that is not
listed are JSON-RPC errors. The server gives a client three rules when it
starts: one corpus is one workspace; pass `session` to continue a
conversation, and without it nothing is stored; and a citation is a path and
a locator, opened through `citation` or in the editor, not by guessing a line.

Neither server writes the configuration, syncs mail, runs the evaluation, or
maintains the cache, and neither writes anything inside an indexed folder.

## Mail

`idxr mail` brings a personal Gmail mailbox into a folder of Markdown and PDF
files, which idxr then indexes and cites like any other folder. It reads the
mailbox and never changes it: nothing is marked read, moved, labelled, or
deleted, and no message is sent to a model or anywhere else.

### Setting up

Gmail needs an app password, not your account password. Turn on 2-Step
Verification for the account, then create an app password at
<https://myaccount.google.com/apppasswords>. A Google Workspace administrator
can block app passwords; such an account cannot be synced this way.

```sh
./idxr mail setup --mail-address you@gmail.com
```

In a terminal, setup asks for the app password without showing it. Without a
terminal it reads `IDXR_MAIL_PASSWORD`. Setup connects to Gmail first and
writes nothing when the password is refused. Once it is accepted, the password
goes to the operating system keyring (service `idxr`, account
`mail:you@gmail.com`), and the address and the mail folder go to the
configuration file. The password is never written to the configuration file,
and there is no flag for it, because a flag shows in the process list and the
shell history. On a machine without a keyring, setup stores nothing, and
`IDXR_MAIL_PASSWORD` must be set for every sync.

The mail folder is `idxr/mail/<address>` under the user data directory:
`$XDG_DATA_HOME` or `~/.local/share` on Linux, `~/Library/Application Support`
on macOS, and `%AppData%` on Windows. Name another with `--mail-folder`. The
home directory, a file system root, and a folder that is the indexed notes
folder, is inside it, or holds it are refused,
and so is one inside idxr's cache or configuration directory or holding
either. The default is accepted even where the operating system puts it under
the configuration directory, as on macOS and Windows. A folder that does not
exist yet is created by the first sync.

### Syncing

```sh
./idxr mail sync
```

The sync reads the mailbox Gmail marks as All Mail, whatever it is called in
the account's language, and so never reads Spam or Trash. Each message becomes
one directory:

```
<mail folder>/2025/03/2025-03-04-1234-1a2b3c4d/
    message.md
    attachment-1-contract.pdf
```

`message.md` has the subject as its title, the sender, recipients, date, and
Message-ID, and the text of the message, with the quoted earlier message at
the end of a reply trimmed. A message with only an HTML body is converted to
text. Only the text and the PDF attachments are downloaded; every other
attachment is counted and left on the server, and so is a PDF larger than
64 MiB. A text longer than 2 MiB is cut, with a note.

Each run fetches only the messages it has not written, newest first, and
removes the files of messages that are no longer in All Mail. An interrupted
sync resumes where it stopped. A message that cannot be read is reported and
tried again on the next run. If Gmail renumbers the mailbox, the folder is
cleared and fetched again.

| Flag | Meaning |
| --- | --- |
| `--since YYYY-MM-DD` | fetch only mail Gmail received on or after that date; the bound is kept for later runs |
| `--all` | clear the bound, and fetch the older mail it left out |
| `--dry-run` | connect and report what would be fetched and removed; write nothing |
| `--yes` | do not ask before a sync of more than 20,000 messages |
| `--quiet` | no progress on standard error |
| `--json` | one document on standard output |

A first sync of a large mailbox can take hours. One that would fetch more
than 20,000 messages asks first in a terminal; without a terminal it needs
`--yes` and otherwise exits 2. Answering no fetches nothing and exits 0.

The summary goes to standard output, and progress and problems to standard
error:

```text
Synced you@gmail.com into /home/you/.local/share/idxr/mail/you@gmail.com (no date bound): 120 fetched, 3 removed, 0 failed, 14 attachments not downloaded.
```

With `--json` the document has `version`, `command` (`mail`), `action`
(`sync`), `ok`, `address`, `folder`, `fetched`, `skipped` (attachments not
downloaded), `removed`, `failed`, `bound`, `dry_run`, `problems`, and `error`.

Then index the mail folder, or open the chat on it:

```sh
./idxr index --folder ~/.local/share/idxr/mail/you@gmail.com
```

**The mail folder is generated.** A file edited there is replaced by the next
sync, and deleting the folder and syncing again rebuilds it. The sync keeps
its record in hidden files in the folder (`.idxr-mail.db` and
`.idxr-mail.lock`), which the index skips. A file you add that is not where
the sync writes messages is left alone. The first sync refuses a folder that
already holds files it did not write, so point `--mail-folder` at a new or
empty folder.

### Status

```sh
./idxr mail status
```

shows the address, the folder, the time of the last successful sync, the
error of a later run that failed, and the number of messages written. It does
not connect. With `--json` the document has `version`, `command`, `action`
(`status`), `ok`, `address`, `folder`, `last_sync`, `last_error`, `messages`,
`problems`, and `error`.

`idxr mail setup --json` writes a document with `version`, `command`,
`action` (`setup`), `ok`, `address`, `folder`, `problems`, and `error`.

### Exit status of mail

| Status | Meaning |
|---|---|
| 0 | the sync finished, nothing was new, or the large-sync question was answered no; status was shown |
| 1 | not set up, or an authentication, network, disk, or state failure |
| 2 | a usage error, or a sync of more than 20,000 messages without a terminal and without `--yes` |
| 130, 143 | interrupted by `SIGINT` or `SIGTERM` |

## Web pages

`idxr web` keeps a readable local copy of the web pages you cite. Each page
becomes one Markdown file in a `Web` folder inside the workspace's folder, so
`idxr index` reads it like any note, a question can cite the page beside a
note, and the text stays when the site changes or disappears.

```sh
./idxr web add https://example.com/guide
./idxr web sync
./idxr index
```

```
Added https://example.com/guide. 1 URL is in /home/you/notes/Web. Run idxr web sync to fetch it.
Synced 1 URL into /home/you/notes/Web: 4 fetched, 0 unchanged, 4 written, 0 removed; 4 pages considered, 0 dropped by a cap.
```

`web sync` writes files and does not index; run `idxr index` after it, or let
the next `idxr ask` do it.

### The Web folder and its state

`web add` records a URL and fetches nothing. The first `add` makes
`<workspace folder>/Web`, mode `0700`, and a hidden state database in it,
`.idxr-web.db`, mode `0600`. The state holds the list of added URLs, the
pages that were written with their final URL, a hash of their text, and
their file's size and time, and the links each added URL led to. The indexer
skips hidden files, so the state, its journal, its lock, and a damaged copy
are never indexed.

**The list of added URLs lives only in that state.** Deleting the `Web`
folder, or losing the state, loses the list: the next `web sync` says so and
fetches nothing, and the URLs must be added again. The page files stay until
you delete them. Three cases:

- **The folder is gone.** `web sync` reports that there is nothing to sync
  and that the added URLs went with the folder. It does not make the folder.
- **The state is gone and the page files remain.** `web sync` makes a new
  state and takes the page files back into it, each one whose header names a
  URL and whose name is the name that title and URL give. It removes none.
  An `add` that runs first also makes the new state, and it says that any
  URLs added before are gone. A page whose URL you add again is found as it
  is and not rewritten; a page whose URL you do not add again stays until you
  delete its file.
- **The state cannot be read** (it is damaged, or something changed its
  tables). The next `add`, `remove`, or `sync` moves it to
  `.idxr-web.db.damaged-<time>`, reports that, makes a new state, and says
  the URLs must be added again. `web status` only reports it. A state
  written by a newer idxr is refused by name and never changed. A state file
  of zero bytes is treated the same way.
- **A run was interrupted.** A `sync` or `add` killed in the middle leaves a
  journal that a read-only `status` cannot roll back. `status` says the run
  was interrupted and names `idxr web sync`; the next writing command
  repairs the state in place, with its list intact.

`web` is one of the three commands that write inside a folder idxr indexes,
and it writes only there: the `Web` folder, the page files it made, and the
hidden files above. A `Web` that is a symbolic link or a file is refused.
The other commands are `google`, which keeps to its own `Google Docs` and
`Drive PDFs` folders the same way, and `db`, which keeps to its `Database` folder; see
[Google Docs](#google-docs) and [PostgreSQL](#postgresql).

### What a sync fetches

A sync fetches each added URL, in the order they were added, and then the
links it found: the links **in the main text** of an added page that stay on
**the same host** as the page's final URL, **one level deep**. A link on a
linked page is not followed, and a link to another host is written in the
text and not fetched. Links to files that are not pages (`.pdf`, images,
archives, and the like) are not fetched either.

- **Redirects** are followed, at most five, and the page is recorded under
  the URL it ends at. Two added URLs that end at one page share one file.
- **`robots.txt`** is read once per host per run, and for every redirect
  target. The group for `idxr` is used when there is one, otherwise the
  group for `*`, and the longest matching `Allow` or `Disallow` decides. A
  `robots.txt` that answers 404 allows everything. One that answers 401 or
  403 is not permission: nothing is fetched from that host in the run. One
  that answers 5xx or 429, or cannot be reached, skips the host for the run.
  In each case the pages already held are kept.
- **One request at a time**, with one second between two requests to a host,
  or the host's `Crawl-delay` up to ten seconds. The user agent is
  `idxr/<version> (+local archive)`.
- **Public addresses only.** A connection is made only to a public address.
  A URL, a redirect, or a host name that leads to this machine, to a private
  or link-local network, or to a cloud metadata address is refused where the
  connection is made, and `web add` refuses such a URL outright. No proxy is
  used.
- **Static HTML only.** A page is `text/html` or `application/xhtml+xml`, at
  most 5 MiB as read, fetched within 30 seconds, and at most 200,000 nodes
  when parsed. No JavaScript runs; a page whose text only appears with
  JavaScript is reported as empty and not written. No cookie is kept, and
  there is no login.
- **Caps.** At most 50 links of one added URL, in the order they appear, and
  at most 200 pages in one run; every added URL is fetched before any link.
  What a cap left out is counted as `dropped` and reported.

### The page file

```markdown
# The Guide

Source: https://example.com/guide

# Guide

Read [the part](https://example.com/part).
```

The first heading is the page's title: its `title`, else its first heading,
else its URL, on one line of at most 200 characters. The `Source` line is
the final URL. The rest is the main text.

The reader takes the page's one `article`, else its `main`, else an element
with `role=main`, else the deepest block that still holds two thirds of the
text that is not link text. Scripts, styles, navigation, forms, frames, and
elements a browser would not show (`hidden`, `aria-hidden`, `display:none`)
are dropped first. Headings, paragraphs, lists, quotes, code, tables, links,
emphasis, line breaks, and images are written as Markdown; an image is its
alt text and its address, and an image with no alt text is left out. Links
are made absolute; a link that is not `http` or `https` is written as its
text. The character set the page declares is decoded to UTF-8.

The name is `<slug>-<eight hex digits>.md`. The slug is the title with
accents folded to ASCII, in lower-case letters, digits, and hyphens, at most
60 characters: `Café` gives `cafe-…`, and a title with no ASCII letter or
digit gives `page-…`. The digits are from a hash of the final URL, so two
pages with one title have two names. The file is written through a hidden
temporary file and renamed into place, mode `0600`.

### Updates and removals

| What the sync finds | What it does |
| --- | --- |
| The same text, the same title, and the file as it wrote it | nothing: the file keeps its modification time |
| New text | writes the file again |
| A new title | writes the file under its new name and removes the old one |
| A file you edited or deleted | writes it again |
| 404 or 410 | removes the file and its record |
| A page that no added URL keeps any more: its URL was removed, or the page that linked to it no longer does | removes the file and its record |
| 401, 403, 429, 5xx, a timeout, a page past a limit, a page `robots.txt` disallows | keeps the file, records the error, reports it, and goes on |

An added URL that fails keeps the links found for it before, so the pages
only it links to are not removed because it failed once.

Only files the state records are replaced or removed, and only while their
header still names the page: a file whose `# title` and `Source` lines were
taken out is no longer the sync's, and it is left alone and reported. Any
other entry in `Web`, such as a note of your own, is left alone and named in
the report of each sync. A page whose name is already taken by a file the state does not
record is reported and not written.

`web remove <url>` takes the URL off the list. Its page, and the linked
pages only it kept, are removed by the next `web sync`.

`web sync --dry-run` fetches and reads the pages as a sync does and reports
what would be added, updated, and removed. It writes no file, no record, no
folder, and no lock.

### Status and output

```sh
./idxr web status
```

```
folder      /home/you/notes/Web
urls        1
pages       4
last sync   2026-12-10 09:05:12 +0000
  https://example.com/guide
```

`last error` is shown when the last sync had a problem: the first problem
and how many there were, or that the run was interrupted. `status` reads the
state without changing it: it makes no folder, no state, and no lock.

The summary goes to standard output; progress and one line per problem go to
standard error. With `--json`, standard output is one document:

```json
{"version":1,"command":"web","action":"sync","ok":true,"folder":"/home/you/notes/Web","fetched":4,"unchanged":0,"written":4,"removed":0,"considered":4,"dropped":0,"dry_run":false,"problems":[],"error":""}
```

```json
{"version":1,"command":"web","action":"status","ok":true,"folder":"/home/you/notes/Web","seeds":[{"url":"https://example.com/guide","page":"https://example.com/guide","last_fetch":"2026-12-10T09:05:10Z","error":""}],"pages":4,"last_sync":"2026-12-10T09:05:12Z","last_error":"","problems":[],"error":""}
```

```json
{"version":1,"command":"web","action":"add","ok":true,"folder":"/home/you/notes/Web","seeds":[{"url":"https://example.com/guide","page":"","last_fetch":"","error":""}],"pages":0,"problems":[],"error":""}
```

`considered` counts every added URL and every same-host link the run looked
at, and `dropped` the ones a cap left out. `seeds` is the list of added
URLs: `page` is the final URL of its page once it was fetched, and `error`
why its last fetch failed. `problems` holds one line per page or file the
run could not handle; `error` is set only when the command itself failed.
`remove` writes the same keys as `add`.

| Flag | Meaning |
| --- | --- |
| `--workspace NAME` | use this workspace for the run instead of the active one; `IDXR_WORKSPACE` does the same |
| `--dry-run` | with `sync`: report what would change and write nothing |
| `--json` | write one JSON document to standard output |

`web` has no `--folder` and ignores `IDXR_FOLDER`: a folder given for one run
is not a workspace and has no `Web` folder. It needs a saved configuration
with a workspace, opens no index, and builds no model client. `idxr web
--help` shows all of this in the terminal.

### Exit status of web

| Status | Meaning |
|---|---|
| 0 | the command completed, also when a page failed; a URL that was already added |
| 1 | the configuration, workspace, folder, state, or lock cannot be used: no configuration, no workspace, an unknown workspace, a state from a newer idxr, a full list of 1000 URLs, another `web` command writing; or the URL to remove is not on the list |
| 2 | a usage error: an unknown subcommand or flag, `--folder`, an extra argument, a URL that is not `http` or `https`, that names this machine, or that is longer than 2048 bytes |
| 130, 143 | interrupted by `SIGINT` or `SIGTERM` |

## Google Docs

`idxr google` keeps a local Markdown copy of the Google Docs you own. Each
document becomes one file in a `Google Docs` folder inside the workspace's
folder, so `idxr index` reads it like any note and a question can cite the
document beside a note. The PDF files you own in Drive are copied as well,
as they are, into a `Drive PDFs` folder beside it, so `idxr index` reads
them page by page and an answer quotes them in place; see
[Drive PDFs](#drive-pdfs).

```sh
./idxr google setup
./idxr google sync
./idxr index
```

```
Google Docs is set up for you@gmail.com. The client secret and the refresh token are in the keyring. Run idxr google sync next.
Synced the Google Docs of you@gmail.com into /home/you/notes/Google Docs: 12 listed, 12 exported, 0 unchanged, 0 removed, 0 failed.
Synced the Drive PDFs of you@gmail.com into /home/you/notes/Drive PDFs: 3 listed, 3 downloaded, 0 unchanged, 0 removed, 0 failed.
```

`google sync` writes files and does not index; run `idxr index` after it, or
let the next `idxr ask` do it.

### Setting up, and the unverified app

idxr ships no OAuth client and no credential: `google setup` takes a client
of your own. In the [Google Cloud console](https://console.cloud.google.com/),
make a project, turn on the Google Drive API, set the OAuth consent screen to
**External** and **publish it to production**, and create an OAuth client of
the type **Desktop app**. Then run `idxr google setup` in a terminal. It
prints what follows, asks for the client ID, asks for the client secret
without showing it, and sends you to Google to consent:

- **The app is unverified.** Google shows a warning for an app it has not
  verified; you go on through "Advanced". The scope idxr asks for,
  `drive.readonly`, is a restricted scope, and an unverified app is subject
  to Google's restricted-scope policy, which limits how many accounts can
  use it. One person with their own client is the case this is for.
- **A Testing app's refresh token expires after seven days.** Leave the
  consent screen in Testing and every sync stops a week later with a refused
  grant, until setup is run again. Publish the app to production.
- **The grant can read all of your Drive.** There is no narrower scope that
  lists and exports the documents you already have. idxr uses it for six
  calls only: it lists the Google Docs and the PDF files you own, exports
  the documents, downloads the PDFs, reads the names of their folders, and
  reads the address of the account. A sync copies the PDFs too unless it is
  given `--no-pdfs`.
- **A personal account is the target.** A Google Workspace administrator may
  block the app; setup says so again when the account is not a `gmail.com`
  address.

The consent runs in a browser. Setup listens on `127.0.0.1`, on a port the
system picks, and the address to open is always printed, whether or not a
browser could be opened here. When the browser is on another machine, such
as with a terminal over SSH, open the printed address there, consent, and
paste the address the browser ends on (it starts with
`http://127.0.0.1:` and that browser cannot load it) back into the terminal.
The request carries an anti-forgery `state` and a PKCE challenge; a redirect
whose `state` does not match is refused and is not used, and no number of
them ends the wait. Setup asks for consent every time it runs, so a new
refresh token is issued, and waits 15 minutes for it.

When the consent arrives, setup names the account that gave it and asks
before it stores anything:

```
The consent was given by you@gmail.com. Store the grant for this account? [y/N]:
```

Answer `y` only when that is your account. Anything else stores nothing.

Setup stores two secrets in the operating system keyring, under service
`idxr`: the client secret, account `google-client-secret:<address>`, and the
refresh token, account `google-refresh-token:<address>`. It writes the two
public values, the client ID and the account, to the configuration file as
`google.client_id` and `google.account`. Neither secret is ever written to
the file, printed, or taken as a flag or a variable, and no error message
carries one. Nothing is stored when the consent is refused, when Google
names no email address for the account, or when any step fails; a setup that
fails leaves an earlier one as it was. A machine without a keyring cannot
keep the grant, and setup says so before it asks for anything.

`idxr config set --google-client-id ID --google-account ADDRESS` writes the
public values, but that is not a setup: without the grant in the keyring,
`google sync` stops and names `idxr google setup`.

### What is copied

Only Google Docs **you own** that are **not in the trash**, and, in a
separate pass, the PDF files you own that are not in the trash; see
[Drive PDFs](#drive-pdfs). Not Sheets, Slides, or Word files; not documents
or PDFs shared with you; not shared drives; not comments or suggestions. The listing asks Drive for exactly
that, and each answer is checked again, so a file of another kind or owner
is never exported even if Drive returned it.

The copy is the text of the document as Drive exports it to Markdown. Images
are not downloaded: where a document holds one, the export's reference to it
stays in the text and its embedded data is left out. Links are left as
exported; none is rewritten to a local file. A Drive folder does not become
a local folder: the files are flat.

### The Google Docs folder and its state

The first `sync` makes `<workspace folder>/Google Docs`, mode `0700`, and a
hidden state database in it, `.idxr-google.db`, mode `0600`, with a schema
version. The state records each document's ID, title, modified time, parent
and Drive folder path, file name, a hash of the file, its link, and the
error of its last failed export, with the time of the last sync and the last
error. The indexer skips hidden files, so the state, its journal, its lock,
a damaged copy, and a temporary file are never indexed. A lock,
`.idxr-google.lock`, lets one sync write at a time; a second one stops with
status 1 and says another run is writing.

- **The state is gone and the files remain.** The next `sync` makes a new
  state, removes nothing, and takes back each file whose name and header
  agree with a document Drive lists; a file that still matches is not
  written again. Any other file is left and named.
- **The state cannot be read** (it is damaged, or something changed its
  tables). The next `sync` moves it to `.idxr-google.db.damaged-<time>`,
  says so, and goes on as with a lost state. `google status` only reports
  it. A state written by a newer idxr is refused by name and never changed.
- **A row was edited.** A record that names anything but the file this tool
  generates for that document is dropped, and the file it named is not
  touched.

`Google Docs` must be a real folder. A symbolic link or a file of that name
is refused before anything is asked of Google, and every file operation is
confined to the folder. Only a file the state records is replaced or
removed, and only while its `Drive` line still names that document: a file
whose header was removed or changed is left alone and named, and its
document is reported as failed until the file is moved away. A note of your
own in the folder is never overwritten or removed, and is named once in the
report.

The state belongs to one account. A sync whose configured account is not
the one the folder was copied from, or whose stored grant turns out to be
another account's, stops with status 1 and changes nothing; otherwise every
file would look deleted. To copy another account, set it up and move the
`Google Docs` folder away first.

### The document file

One file per document, named from the title and eight hexadecimal digits of
a hash of the document ID: `quarterly-plan-3f9a1c2e.md`. The title is
lower-cased, accents are folded, and anything that is not an ASCII letter or
digit becomes a hyphen; a title with no ASCII letter or digit, such as one
in Japanese, gives `doc-…`. Two documents with one title get two names, and
a renamed document gets a new file, with the old one removed.

```markdown
# Quarterly Plan

Drive: https://docs.google.com/document/d/1AbCdEfGhIjKlMnOpQrStUvWxYz/edit?usp=drivesdk

Folder: My Drive / Plans / 2026

The text of the document, as Drive exports it.
```

The `Folder` line is the document's place in Drive: `My Drive` for a
document in the root, then each folder down to the one that holds it. A
document that lists more than one parent uses the first parent ID in sorted
order, so the path is the same on every run. The title and the folder path
are cleaned to one line and every character Markdown acts on is escaped, so
a title cannot start another header line, a link, an image, or a bare
address a viewer would link; the link is written only when it is a plain
`docs.google.com` address of that document, and otherwise the address built
from the document ID is. Files are written through a hidden
temporary file and renamed into place, mode `0600`.

### Updates and removals

A sync exports a document when it is new, when its modified time, title,
link, or Drive folder path differs from the last sync, or when its file here
is missing or no longer has the content that was written. So an edit made to
the text of a file in `Google Docs` is replaced by the next sync: edit the
document, not the copy. A document that did not change is not exported again, and the
state is updated only after the file is written.

A file is removed only when its document is no longer in the listing,
because it was deleted, moved to the trash, or is no longer yours, and only
when the listing was complete. A listing that fails on any page stops the
run with status 1 and changes nothing. A listing Drive marks as incomplete
is used for additions and updates and removes nothing.

One document does not stop the run:

- **A rate limit is backed off.** A 429, a 403 that names a rate limit or
  carries `Retry-After`, and a server error are sent again after a wait that
  doubles from one second, with a random part, up to 60 seconds, at most
  five attempts. Any other 403 is that document's failure and is not sent
  again.
- **A document over Drive's export size ceiling of 10 MB** is reported by
  name and keeps its old copy.
- **A failed export or write** is reported, the file and its record stay,
  and the next run tries again.
- **Five documents in a row that fail because Drive does not answer** stop
  the run, since the rest would fail the same way.
- **A grant Google refuses** stops the run at once with status 1 and names
  `idxr google setup`. Nothing is removed.

### Drive PDFs

`google sync` runs two passes: the Docs, then the PDFs. The PDF pass lists
the files of type `application/pdf` that **you own** and that are **not in
the trash**, with the same grant, and downloads each one as Drive holds it:
no conversion to Markdown and no header, and the sync does no OCR itself.
`idxr index` reads them page by page with `pdftotext`, as it reads any PDF,
so an answer cites `Drive PDFs/report-1a2b3c4d.pdf` and a page. `idxr index`
can OCR the copied PDF's scanned pages when `tesseract` and `pdftoppm` are
installed (see [Scanned PDFs and OCR](#scanned-pdfs-and-ocr)); without them
a scanned PDF has no text and is indexed as `no_text`. PDFs shared with you, PDFs in shared drives, and
PDFs owned by someone else are not copied. `--no-pdfs` skips the pass and
leaves the `Drive PDFs` folder, its state, and its files as they are.

The first PDF pass makes `<workspace folder>/Drive PDFs`, mode `0700`, and a
hidden state in it, `.idxr-drive-pdfs.db`, mode `0600`, with a schema
version, and a lock, `.idxr-drive-pdfs.lock`. The state records each PDF's
ID, title, modified time, Drive's MD5 and size, parent and Drive folder
path, file name, the SHA-256 of the file, and the error of its last failed
copy, with the time of the last PDF sync and its last error. It follows
every rule of the `Google Docs` state: a damaged state is moved to
`.idxr-drive-pdfs.db.damaged-<time>`, one from a newer idxr is refused, the
folder must be a real folder, and the state belongs to one account. The
`Google Docs` folder and its state are not touched by the PDF pass.

The files are flat, one per PDF, named from the title without its `.pdf`
and eight hexadecimal digits of a hash of the Drive ID: `Q3 Report.pdf`
becomes `q3-report-1a2b3c4d.pdf`, and a title with no ASCII letter or
digit gives `doc-…`. The Drive folder path is only in the state. Each file
is downloaded into a hidden temporary file, checked against the MD5 and
size Drive gives, and put into place, mode `0600`, only while the name is
still free or still holds the file that was recorded; a file that took the
name, or was edited, during the download is left and the PDF reported. A
PDF that Drive gives no MD5 for is reported and not downloaded.

- **A PDF is downloaded again only when its bytes changed:** when Drive's
  MD5 or size is not the one of the file here, or the file is missing. A new
  title renames the file; a new Drive folder is only recorded.
- **A PDF file changed here is never replaced or removed.** A PDF has no
  header to say whose it is, so the file must still have the SHA-256 that
  was recorded. One that does not is left, the PDF is reported as failed on
  every run until the file is moved away, and then it is downloaded again.
  A file that holds exactly the bytes Drive gives, as a run stopped between
  the file and its record leaves it, is recorded again instead.
- **A PDF that is gone** from a complete listing has its file removed while
  the file is still the one written; otherwise the file is left and named,
  and its record is dropped. A failed or incomplete listing removes nothing.
- **A lost state removes nothing.** A file at the name a PDF would get is
  kept, without a download, when its size and MD5 are the ones Drive gives;
  any other file is left and named, and that PDF is not written.
- **A PDF over 256 MiB** is reported by name and not downloaded, and its old
  copy is kept. A download has 15 minutes, retries included, not the two
  minutes of a listing.
- **One PDF does not stop the run.** Rate limits, the 403 rule, and the
  five-in-a-row stop are those of the documents; a PDF that fails keeps its
  old file and record.

The two passes are independent. When one cannot run at all, such as when
its folder is not a real folder, its state is from a newer idxr, or its
listing fails, the other still runs and its work is kept and reported, and
the command exits 1. A refused grant stops both.

### The dry run

`idxr google sync --dry-run` lists the documents and the PDFs and reports
how many of each would be added, updated, and removed. It exports and
downloads nothing and writes no file, no record, no folder, and no lock,
also on a workspace that has no `Google Docs` or `Drive PDFs` folder yet.

```
Dry run for /home/you/notes/Google Docs: 1 document would be added, 2 updated, and 1 removed; 12 listed, 9 unchanged, 0 failed. Nothing was written.
Dry run for /home/you/notes/Drive PDFs: 1 PDF would be added, 0 updated, and 0 removed; 3 listed, 2 unchanged, 0 failed. Nothing was written.
```

### Status and output

```sh
./idxr google status
```

```
account     you@gmail.com
folder      /home/you/notes/Google Docs
documents   12
last sync   2026-12-13 09:05:12 +0000
last error  none
pdf folder  /home/you/notes/Drive PDFs
pdfs        3
pdf sync    2026-12-13 09:05:14 +0000
pdf error   none
```

`last error` is the first problem of the last sync and how many there were,
or that the run was interrupted or stopped; `pdf sync` and `pdf error` are
the same for the PDF pass, which keeps its own state. `status` reads both
states without changing them and does not connect: it makes no folder, no
state, and no lock, and before the first sync it shows zero documents and
zero PDFs and exits 0. A damaged PDF state, or one from a newer idxr, makes
it exit 1 with the same message as for the documents.

The summary and the status go to standard output; progress and one line per
problem go to standard error. With `--json`, standard output is one
document:

```json
{"version":1,"command":"google","action":"sync","ok":true,"folder":"/home/you/notes/Google Docs","listed":12,"exported":12,"unchanged":0,"removed":0,"failed":0,"dry_run":false,"pdfs":{"listed":3,"downloaded":3,"unchanged":0,"removed":0,"failed":0},"problems":[],"error":""}
```

```json
{"version":1,"command":"google","action":"status","ok":true,"folder":"/home/you/notes/Google Docs","account":"you@gmail.com","documents":12,"last_sync":"2026-12-13T09:05:12Z","last_error":"","pdfs":{"count":3,"last_sync":"2026-12-13T09:05:14Z","last_error":""},"problems":[],"error":""}
```

Every listed document is in exactly one of `exported`, `unchanged`, and
`failed`; with `--dry-run`, `exported` counts the files that would be
written. The top-level `folder`, counts, `documents`, `last_sync`, and
`last_error` are the documents'. The `pdfs` object is the PDF pass's: every
listed PDF is in exactly one of its `downloaded`, `unchanged`, and
`failed`, and with `--no-pdfs` all of them are zero. `problems` holds one line per document or file the run could not
handle; `error` is set only when the command itself failed. A usage error
writes the shared keys: `version`, `command`, `action`, `ok`, `folder`,
`problems`, and `error`.

| Flag | Meaning |
| --- | --- |
| `--workspace NAME` | with `sync` and `status`: use this workspace for the run instead of the active one; `IDXR_WORKSPACE` does the same |
| `--dry-run` | with `sync`: report what would change and write nothing |
| `--no-pdfs` | with `sync`: skip the PDF pass; the `Drive PDFs` folder, its state, and its files are left as they are |
| `--json` | with `sync` and `status`: write one JSON document to standard output |

`setup` takes none of these: it is for the whole configuration, it talks to
a person, and it is the one `google` command that writes the configuration
file. `google` has no `--folder` and ignores `IDXR_FOLDER`: a folder given
for one run is not a workspace and has no `Google Docs` folder. `sync` and
`status` need a saved configuration with a workspace, open no index, and
build no model client. `idxr google --help` shows all of this in the
terminal.

### Exit status of google

| Status | Meaning |
|---|---|
| 0 | the command completed, also when a document or a PDF failed; status before the first sync |
| 1 | setup has not been run, or the keyring holds no grant; the configuration, workspace, folder, state, or lock cannot be used: no configuration, no workspace, an unknown workspace, a `Google Docs` or `Drive PDFs` that is not a real folder, a state from a newer idxr, another `google sync` writing; the grant or a folder belongs to another account; a listing failed; Google refused the grant; the consent was refused, not confirmed, or failed. When one pass of `sync` fails this way, the other still runs and its work is kept |
| 2 | a usage error: an unknown subcommand or flag, `--folder`, an extra argument, a flag given to `setup`, `--dry-run` or `--no-pdfs` given to `status`, or `setup` without a terminal |
| 130, 143 | interrupted by `SIGINT` or `SIGTERM` |

## PostgreSQL

`idxr db` keeps a local Markdown description of the schema of a PostgreSQL
database. Each table, view, function, and type becomes one file in a
`Database` folder inside the workspace's folder, so `idxr index` reads it
like any note and a question can cite a table or a function beside a note.
It reads the database and never writes to it.

```sh
./idxr db setup --db-host db.example.com --db-database app --db-user reader
./idxr db sync
./idxr index
```

```
The database db.example.com:5432/app is set up for the user reader. The files go to the Database folder of the workspace. The password is in the keyring. Run idxr db sync next.
Synced the schema of db.example.com:5432/app into /home/you/notes/Database: 42 listed, 42 written, 0 unchanged, 0 removed, 0 failed.
```

`db sync` writes files and does not index; run `idxr index` after it, or let
the next `idxr ask` do it.

### Setting up, and the password

`db setup` takes the connection, checks it, and only then saves it:

| Flag | Variable | Setting | Value |
| --- | --- | --- | --- |
| `--db-host` | `IDXR_DB_HOST` | `db.host` | the server: one host name or address |
| `--db-port` | `IDXR_DB_PORT` | `db.port` | the port; 5432 when it is not given |
| `--db-database` | `IDXR_DB_DATABASE` | `db.database` | the database, as PostgreSQL has it |
| `--db-user` | `IDXR_DB_USER` | `db.user` | the role to connect as |
| `--db-sslmode` | `IDXR_DB_SSLMODE` | `db.sslmode` | `disable`, `allow`, `prefer`, `require`, `verify-ca`, or `verify-full`; `prefer` when it is not given |
| `--db-folder` | `IDXR_DB_FOLDER` | `db.folder` | where the files are written; empty is `Database` in the workspace |

The host, the database, and the user are required. In a terminal, setup asks
for one that is missing and for the password without showing it; pressing
Enter keeps a password that is already set. Without a terminal it needs the
three values from flags, variables, or the file, and exits 2 naming the flag
and the variable of one that is missing.

Setup connects with the values in a read-only transaction first, and writes
nothing when the server refuses them or cannot be reached. It then stores
the password in the operating system keyring, under service `idxr` and
account `db:<user>@<host>:<port>/<database>`, with the host in lower case,
and writes the connection to the configuration file. The password is never
written to the configuration file, never a flag, and never shown.

The password comes from the keyring, then from `IDXR_DB_PASSWORD`:

- With a keyring, setup stores the password there, and a sync reads it from
  there first.
- Without a keyring, setup needs `IDXR_DB_PASSWORD`, stores nothing, and
  every sync reads the variable.
- With neither, setup refuses and names both places.
- Setup uses the password the keyring holds from an earlier setup when it
  is set, and `IDXR_DB_PASSWORD` otherwise. On a terminal, typing a password
  replaces the stored one, and Enter keeps the keyring password when it is
  set, or `IDXR_DB_PASSWORD` otherwise.

When setup changes the connection, it removes the keyring entry of the
earlier one after the new one is stored. Writing the connection with
`idxr config set` stores no password and checks nothing against the server:
`db sync` then exits 1 and names `idxr db setup`.

Setup prints this before it asks for anything:

- **Function bodies, column defaults, and comments are copied as they are.**
  They can contain secrets, such as a key written into a function. idxr
  does not look for secrets: the only text it removes is the configured
  database password, which is written as `[redacted]` in a generated file.
- **Sampled rows are copied into the indexed folder.** With `--samples`,
  rows of your tables are written into files that idxr indexes, and a remote
  model that answers a question can be sent them.
- **Samples are off by default.** No rows are copied unless `--samples` is
  given.
- **Read-only.** Every sync reads in a read-only transaction and never
  writes to the database. A read-only database role is recommended as well:
  one that can connect and read the catalog, and nothing else.

`sslmode` has the meaning it has for every PostgreSQL client. `prefer` and
`require` encrypt when the server allows it and do not check which server
answers, and `verify-ca` checks the certificate and not the host name; only
`verify-full` checks both. Use `verify-full` for a server on another
machine: setup says so when the host is not this machine and the mode is
weaker. In every mode but `verify-full`, a server that asks for the password
in the clear is refused, so the password itself is never sent to a server
that was not checked; a server that asks with `md5` or `scram-sha-256` is
answered, as every PostgreSQL client answers it. The
certificate files are the ones other PostgreSQL clients use
(`PGSSLROOTCERT`, `PGSSLCERT`, `PGSSLKEY`, or `~/.postgresql/`); the host,
the port, the database, the user, and the mode always come from idxr's own
settings, never from `PGHOST` and the like.

### What is copied

A sync reads the catalog of the database in one read-only, repeatable-read
transaction, so every query sees the same moment, and copies every schema
except the system ones (`pg_catalog`, `information_schema`, and the schemas
whose name starts with `pg_`, which include the temporary ones):

- ordinary tables and partitioned tables, with their columns, types,
  nullability, defaults, comments, constraints, indexes, and triggers;
- views and materialized views, with their definition and columns, and the
  indexes of a materialized view;
- functions and procedures, with their signature, argument types, return
  type, language, volatility, and definition;
- enums, domains, ranges, and composite types;
- the installed extensions, one file each.

It does not copy child partitions (the parent's file has the partition key),
foreign tables, sequences, aggregates, window functions, operators, or
anything an extension owns: an extension's tables, functions, and types are
named by the extension's file and are not objects of their schema. The
constructor functions PostgreSQL makes for a range type are left out the
same way. Constraints, indexes, and triggers have no files of their own;
they are in their table's file. The server must be PostgreSQL 12 or newer.

### The Database folder and its state

```
Database/
  extensions/<name>.md
  <schema>/tables/<name>.md
  <schema>/views/<name>.md
  <schema>/functions/<name>.md
  <schema>/types/<name>.md
```

Materialized views are under `views/`, and procedures under `functions/`.
The folder is made with mode `0700` and each file with mode `0600`. A hidden
state database, `.idxr-db.db`, records each object's identity, kind, schema,
name, file, content hash, and catalog object ID, the database the files were
copied from, the last sync, and the last error. Beside it are
`.idxr-db.lock`, which lets one sync write at a time, and
`.idxr-db.db.damaged-<time>` when a state that could not be read was moved
aside. `idxr index` skips hidden entries, so it reads the Markdown and none
of these, and no temporary file of a run that was interrupted.

A directory or file name is made from the schema or object name: accents
folded to ASCII, lower-case letters, digits, and hyphens, and `object` when
nothing usable remains. A function or procedure with arguments has their
types in its name, so two overloads differ:
`functions/order-total-integer-text.md`. A name is at most 100 bytes; a
longer one is cut and gets a hyphen and eight hexadecimal digits of a hash
of the object's identity. Two objects that would still get one file name
are told apart by the catalog object ID of the later one, and two schemas
that would get one directory by a short hash of the later schema's name.

- **The folder belongs to one database.** The state records the host in
  lower case, the port, and the database name as PostgreSQL has it. A sync
  for another host, port, or database changes nothing, names both, and makes
  no lock file; `Reports` and `reports` are two databases, and
  `DB.example.com` and `db.example.com` one server. Move the folder away to
  start a copy for another database.
- **`Database` must be a real folder.** A symbolic link or a file of that
  name is refused and nothing is written. A link among the schema and kind
  directories is not written through: the objects that would go there fail
  and are reported.
- **A second sync fails.** While one sync holds the lock, another exits 1
  and says another run is writing the folder.
- **The state could not be read.** The next sync moves it to
  `.idxr-db.db.damaged-<time>`, reports that, makes a new state, takes back
  the files whose header names their object, and removes nothing.
  `db status` only reports it, exits 1, and names the next sync. A state
  written by a newer idxr is refused by name and never changed.
- **A run was interrupted.** The next sync repairs the state in place and
  removes the temporary files.

#### A folder of its own

`db.folder` names another place for the files: an absolute path, or one that
starts with `~/`. It must be a folder of its own. It may not be the root of
a file system, your home directory, or a folder that holds it; it may not be
a workspace's folder or, for `idxr config`, the folder of the run, inside
one, or holding one; it may not be the mail folder, inside it, or holding it;
and it may not be inside idxr's cache, configuration, or state directory or
hold one. The rule is checked by `db setup`, `db sync`, `db status`,
`idxr config`, and `idxr config set`, and when a workspace is added; the mail
folder is checked against it in the same places. The `db` commands ignore
`IDXR_FOLDER`, so that variable does not affect their check. The folder need not exist: the first sync
creates it.

A folder named this way is outside every workspace, so it is **not indexed
with any workspace**. Index it for a run with
`idxr index --folder <db.folder>`, or leave `db.folder` empty to keep the
description in the workspace's `Database` folder.

### The object file

Each file starts with the object's name and four lines that name it:

    # orders

    Kind: table
    Schema: public
    Database: app
    Object: table public.orders

    Orders placed by customers.

    ## Columns

    | Column | Type | Nullable | Default | Comment |
    | --- | --- | --- | --- | --- |
    | id | bigint | no | generated always as identity |  |
    | customer_id | bigint | no |  | Who ordered |
    | total | numeric(10,2) | yes | 0 |  |

    ## Constraints

    orders_pkey (primary key)

    ```sql
    PRIMARY KEY (id)
    ```

    ## Indexes

    orders_pkey

    ```sql
    CREATE UNIQUE INDEX orders_pkey ON public.orders USING btree (id)
    ```

`Kind` is `table`, `partitioned table`, `view`, `materialized view`,
`function`, `procedure`, `type`, or `extension`. `Object` is the identity
the state records, such as `table public.orders`,
`function public.order_total(integer, text)`, or `extension pgcrypto`; it is
what a later sync reads back before it replaces or removes the file. A
function's or procedure's file has `Signature`, `Argument types`,
`Language`, and `Volatility` lines, with `Returns` for a function only, and a
`Definition` section with what `pg_get_functiondef` returns, which holds a
body written as text and a SQL-standard body (`BEGIN ATOMIC ... END`) alike. A definition over 256 KiB
is cut there, and a note under it names the original size in bytes. A type's
file has its enum labels, its domain base type, default, and constraints,
its range subtype, or its composite attributes.

Every name is written with its schema unless it is in `pg_catalog`, whatever
the search path of the role, and the file holds no time, so the same schema
always gives the same file. A name, a comment, and a default are cleaned to
one line and escaped, so none can start another header line, a heading, a
link, or a table row; a default `'new'::public.status` is written
`'new'\:\:public.status`. A definition is written in a fenced block whose
fence is longer than any run of backticks inside it.

### Updates and removals of the description

Every sync reads the whole catalog; it is small beside the notes, and the
catalog has no reliable sign of what changed. What is written is decided by
content:

- **An object that did not change** is not written again.
- **An object that changed**, or whose file was edited or deleted here, is
  written again from the catalog. The state is updated only after the file
  is written.
- **An object that fails**, because it could not be rendered or its file
  could not be written, keeps its old file and record, the error is
  recorded for `db status`, and the run goes on. The status is still 0.
- **A renamed or moved object** gets its new file, and its old file is
  removed in the same run.
- **An object that is gone from the database** has its file removed and its
  record dropped, and only after every catalog query completed. A read that
  fails or is interrupted removes nothing and exits 1 or 130.

Only a file the state records, whose `Object` line still names the recorded
object, is ever replaced or removed. A recorded file whose `Object` line was
changed is left alone and named. A file you put in the folder is never
overwritten or removed and is named once in the report. A record that names
anything but a generated path is dropped without touching a file.

When the state is lost, nothing is removed. A file with the generated name
whose `Object` line names a listed object is taken back, and written again
only when its content differs; any other file is left and reported.

### Sample rows

Samples are off by default. `db sync --samples N` copies up to N rows from
every table and partitioned table into a `Sample rows` section of its file;
N is a whole number from 0 to 5, and 0 is none.

```sh
./idxr db sync --samples 2
```

```
Synced the schema of db.example.com:5432/app into /home/you/notes/Database: 42 listed, 9 written, 33 unchanged, 0 removed, 0 failed, 9 tables sampled.
```

- A number above 5 is read as 5, and the summary says so. A negative number
  or a text is a usage error, status 2, and no sync runs.
- The rows are ordered by the primary key, by `ctid` for an ordinary table
  without one, and in table order for a partitioned table without one. The
  section's heading says how many rows were read, from where, and in which
  order.
- A value is read as text and cut at 80 characters, with `…` where it was
  cut. A `bytea` value is shown as its size, such as `(5 bytes)`, and a null
  as `NULL`.
- A table the role cannot read is written without rows, the skip is reported
  with the server's reason, and the next table is still sampled. Each
  table's query runs in a savepoint of the read-only transaction, so one
  refusal does not end the read. A table with a row security policy that
  applies to the role is skipped the same way: the policy's functions are
  not run as the role. A value is written by the output function of its
  type, never by a cast its owner made. A table that takes longer than ten seconds
  is skipped the same way: a table without a primary key is read in the
  order of its rows, which on a very large table is slow.
- Views and materialized views are never sampled: reading a view can run any
  function it names.

The rows are part of the file. A later sync without `--samples` writes the
files again without them, and a later sync with `--samples` reads the rows
again.

### The dry run of db

`db sync --dry-run` connects, reads the catalog, and reports what a sync
would add, update, and remove. It creates no folder, no state, no lock, and
no file, also on a workspace that has no `Database` folder yet.

```sh
./idxr db sync --dry-run
```

```
Dry run for db.example.com:5432/app into /home/you/notes/Database: 2 objects would be added, 1 updated, and 1 removed; 44 listed, 41 unchanged, 0 failed. Nothing was written.
```

### Status and output of db

`db status` shows the connection, the folder, the number of objects, the
last sync, and the last error. It reads the state and nothing else: it does
not connect, does not read the password, and creates nothing. Before the
first sync it shows zero objects and exits 0.

```sh
./idxr db status
```

```
host        db.example.com
port        5432
database    app
user        reader
folder      /home/you/notes/Database (default)
objects     42
last sync   2026-12-15 09:00:00 +0000
last error  none
```

The summary and the status go to standard output; progress and one line per
problem go to standard error. With `--json`, standard output holds one
document, which never holds the password:

```sh
./idxr db sync --json
```

```json
{"version":1,"command":"db","action":"sync","ok":true,"folder":"/home/you/notes/Database","listed":42,"written":0,"unchanged":42,"removed":0,"failed":0,"sampled":0,"dry_run":false,"problems":[],"error":""}
```

Every document has `version`, `command` (`db`), `action`, `ok`, `folder`,
`problems`, and `error`. A sync document adds `listed`, `written`,
`unchanged`, `removed`, `failed`, `sampled`, and `dry_run`; every listed
object is written, unchanged, or failed, and with `dry_run` the counts are
what a sync would do. A status document adds `host`, `port`, `database`,
`user`, `objects`, `last_sync` (RFC 3339, or empty), and `last_error`. A
setup document adds `host`, `port`, `database`, and `user`.

`sync` and `status` use the active workspace; `--workspace NAME` or
`IDXR_WORKSPACE` selects another. `db` has no `--folder`, takes no argument,
and ignores `IDXR_FOLDER`. `setup` is for the whole configuration and takes
no `--workspace`, `--dry-run`, or `--samples`. `sync` and `status` open
neither the index nor a model, so a remote model that was not confirmed does
not stop them. See `idxr db --help`.

### Exit status of db

| Status | Meaning |
|---|---|
| 0 | the command completed; also when an object failed, which `failed` counts |
| 1 | the configuration, workspace, folder, state, or lock cannot be used; no connection is set up or no password is found; the server refused the connection; the catalog could not be read; the folder belongs to another database |
| 2 | a usage error: `--folder`, an argument, a flag of another subcommand, a `--samples` that is not a count, or `setup` without a terminal and without the host, the database, or the user |
| 130, 143 | interrupted by `SIGINT` or `SIGTERM` |

## Configuration

The setup screen is the guided way to configure idxr. `config` is the way
without a terminal: it shows the settings, checks them, and writes the file.

```sh
./idxr config
```

```text
configuration  /home/you/.config/idxr/config.json, version 2
workspaces     default  /home/you/notes  (active)
folder         /home/you/notes
chat           none, context window automatic (0)
search         keyword, tokenizer english, embedding price not set (0), re-ranking off, relevance floor automatic (0)
local          http://localhost:11434
remote         https://api.openai.com/v1
credential     keyring idxr, account api-key, env IDXR_API_KEY
mail           address (none), folder default
google         not set; run idxr google setup
db             not set; run idxr db setup (folder Database in the workspace (default))
ocr            language eng (default)
tui            motion full (default)
redaction      allow none (default)
ok
```

The settings go to standard output. Each problem goes to standard error on a
line of its own, and the last line of standard output is then `not usable`.
The status is 0 when the settings are usable, 1 when they are not or the file
cannot be read, and 2 for a usage error. With `--json`, standard output holds
one document:

```sh
./idxr config --json
```

```json
{"version":1,"command":"config","ok":true,"path":"/home/you/.config/idxr/config.json","written":false,"config":{"version":2,"workspaces":[{"name":"default","folder":"/home/you/notes"}],"active":"default","folder":"/home/you/notes","chat":{"backend":"none","local_model":"","remote_model":"","context_tokens":0},"search":{"mode":"keyword","embedding_backend":"local","embedding_model":"nomic-embed-text","remote_embedding_model":"","tokenizer":"english","rerank":"off","embedding_price_per_million":0,"min_cosine":0},"local":{"url":"http://localhost:11434"},"remote":{"url":"https://api.openai.com/v1"},"credential":{"keyring_service":"idxr","keyring_account":"api-key","env":"IDXR_API_KEY"},"mail":{"address":"","folder":""},"google":{"client_id":"","account":""},"db":{"host":"","port":5432,"database":"","user":"","sslmode":"prefer","folder":""}},"problems":[],"warning":"","error":""}
```

The document's `version` is the version of these documents, as for `index`
and `ask`; the version of the configuration is `config.version`.
`config.workspaces` and `config.active` are the list and the active name as
the file holds them; `config.folder` is the folder the settings use: the
selected workspace's, or a folder given for the run. With more than one
workspace the text form lists each on its own line, marks the file's active
one, and marks the one `--workspace` or `IDXR_WORKSPACE` selected when it is
another. `config` checks every workspace's folder, so a folder that went
missing is a problem even when another workspace is selected. `problems`
holds one sentence per problem, and `config` is `null` when the file cannot
be read. The `credential` names say where the API key is looked for. The key
itself is never a setting and is never printed. `mail` is the account
`idxr mail` syncs and its folder; see [Mail](#mail). The mail app password is
not a setting either. `google` is the OAuth client ID and the account of
`idxr google`; see [Google Docs](#google-docs). Both are public values and
are given together or not at all: a client ID that does not end in
`.apps.googleusercontent.com`, an account that is not one bare address, and
one of the two without the other are each a problem that names the setting.
The client secret and the refresh token are in the keyring, and `config`
never reads it. `db` is the connection of `idxr db` and the folder its
files go to; see [PostgreSQL](#postgresql). The host, the database, and the
user are given together or not at all: one or two of them without the rest,
a port that is not a number from 1 to 65535, an sslmode that is not one of
the six, and a name with a line break or a control character are each a
problem that names the setting. An empty port is 5432 and an empty sslmode
`prefer`. The database password is in the keyring or in `IDXR_DB_PASSWORD`;
`config` reads neither and connects to nothing. `ocr` is the language
scanned PDF pages are recognized with; see
[The OCR language](#the-ocr-language). Its line shows `language eng
(default)` when no language is set, and the language without the mark when
the file, `IDXR_OCR_LANGUAGE`, or `--ocr-language` sets one. The document
shows `config.ocr`, as in `"ocr":{"language":"ind+eng"}`, only when the
settings hold the section: a file with an empty section shows
`"ocr":{"language":""}`, and a file without one, or with `null`, shows no
`ocr` key. `tui` is the motion of the
terminal chat; see
[Settings only the file holds](#settings-only-the-file-holds). The document
shows `config.tui` only when the file holds it.

### Where the settings come from

The commands (`index`, `ask`, `doctor`, `config`, `mail`, and `watch`) build
their settings from the defaults, then the configuration file, then the
environment, then their flags. A variable that is empty is not set. The
configuration file has two layers of its own for the search and OCR
settings: the global sections, and over them the settings the selected
workspace sets for itself; see [Workspace settings](#workspace-settings).

| Variable | Flag of `config` | Setting in the file | Values |
| --- | --- | --- | --- |
| `IDXR_WORKSPACE` | `--workspace` | selects one of `workspaces` | a workspace name; the file's `active` stays as it is |
| `IDXR_FOLDER` | `--folder` | the selected entry of `workspaces`, for `config set` only | a folder for one run; it wins over a workspace, except with `web`, `google`, `db`, `sessions`, `contents`, and `related`, which refuse `--folder`; `web`, `google`, `db`, `contents`, and `related` ignore the variable and use the workspace |
| `IDXR_CHAT` | `--chat` | `chat.backend` | `none`, `local`, `remote` |
| `IDXR_LOCAL_MODEL` | `--local-model` | `chat.local_model` | a model of the local service |
| `IDXR_REMOTE_MODEL` | `--remote-model` | `chat.remote_model` | a model of the API endpoint |
| `IDXR_CONTEXT_TOKENS` | `--context-tokens` | `chat.context_tokens` | the chat model's context window in tokens, 0 to 1000000; 0 is automatic |
| `IDXR_LOCAL_URL` | `--local-url` | `local.url` | an address on this machine |
| `IDXR_REMOTE_URL` | `--remote-url` | `remote.url` | an `https` address |
| `IDXR_SEARCH` | `--search` | `search.mode` | `keyword`, `hybrid` |
| `IDXR_EMBED_BACKEND` | `--embed-backend` | `search.embedding_backend` | `local`, `remote` |
| `IDXR_EMBED_MODEL` | `--embed-model` | `search.embedding_model` | a model of the local service |
| `IDXR_REMOTE_EMBED_MODEL` | `--remote-embed-model` | `search.remote_embedding_model` | a model of the API endpoint |
| `IDXR_TOKENIZER` | `--tokenizer` | `search.tokenizer` | `english`, `unicode`, `trigram`; see [The keyword tokenizer](#the-keyword-tokenizer) |
| `IDXR_RERANK` | `--rerank` | `search.rerank` | `off`, `on`; `off` is the default; see [How passages are chosen](#how-passages-are-chosen) |
| `IDXR_EMBED_PRICE` | `--embed-price` | `search.embedding_price_per_million` | US dollars per million embedding tokens, 0 to 1000000; 0 means not set; see [The embedding estimate](#the-embedding-estimate) |
| `IDXR_MIN_COSINE` | `--min-cosine` | `search.min_cosine` | the relevance floor of meaning-based search, 0 to 1; 0 is automatic: the floor follows the embedding model; see [The relevance floor](#the-relevance-floor) |
| `IDXR_MAIL_ADDRESS` | `--mail-address` | `mail.address` | one bare Gmail address, such as `you@gmail.com` |
| `IDXR_MAIL_FOLDER` | `--mail-folder` | `mail.folder` | an absolute folder, or `~/...`; empty is the default |
| `IDXR_GOOGLE_CLIENT_ID` | `--google-client-id` | `google.client_id` | the ID of your own OAuth client, which ends in `.apps.googleusercontent.com`; given with the account, or not at all |
| `IDXR_GOOGLE_ACCOUNT` | `--google-account` | `google.account` | one bare address, such as `you@gmail.com`; given with the client ID, or not at all |
| `IDXR_DB_HOST` | `--db-host` | `db.host` | the PostgreSQL server: one host name or address; given with the database and the user, or not at all |
| `IDXR_DB_PORT` | `--db-port` | `db.port` | the port, 1 to 65535; 5432 when it is not set |
| `IDXR_DB_DATABASE` | `--db-database` | `db.database` | the database, as PostgreSQL has it; its case is kept |
| `IDXR_DB_USER` | `--db-user` | `db.user` | the role to connect as; its case is kept |
| `IDXR_DB_SSLMODE` | `--db-sslmode` | `db.sslmode` | `disable`, `allow`, `prefer`, `require`, `verify-ca`, `verify-full`; `prefer` when it is not set |
| `IDXR_DB_FOLDER` | `--db-folder` | `db.folder` | an absolute folder of its own, or `~/...`; empty is `Database` in the workspace; see [A folder of its own](#a-folder-of-its-own) |
| `IDXR_OCR_LANGUAGE` | `--ocr-language` | `ocr.language` | one to eight tesseract language names joined by `+`, such as `ind+eng` or `script/Latin+eng`; `eng` when it is not set, and an empty flag clears it; see [The OCR language](#the-ocr-language) |

`index`, `ask`, `doctor`, and `watch` take only `--workspace` and `--folder`,
which override `IDXR_WORKSPACE` and `IDXR_FOLDER` for that run; they refuse
the two flags together. A folder, from `IDXR_FOLDER` or `--folder`, wins over a
workspace, from `IDXR_WORKSPACE` or `--workspace`: `IDXR_WORKSPACE=work idxr
index --folder ~/notes` indexes `~/notes`. A workspace name the file does not
hold stops the command with status 1 and names `idxr workspace list`. A
value idxr does not understand stops the
command, and the message names the variable or flag it came from. `doctor`
names the variables that changed the configuration, and `config` lists them
on an `overrides` line.

The terminal chat and the setup screen do not read these variables. They
show and run what the setup screen saved, so a variable left in a shell
cannot change what the screen shows or where it sends anything.

The environment is laid over a saved configuration; it does not replace one.
`index` and `ask` still stop when there is no file.

A setting from the environment acts exactly as the same setting in the file
would. A variable that changes the embedding model, for example, makes the
next `index` run rebuild the embeddings, and the run says so.

### Settings only the file holds

Three settings have no variable and no flag; they are set by editing the file,
and a file without them reads as their default. `config` checks them, and
`config set` keeps them as they are.

- `chunking`, with `max_chars` and `overlap`, changes how files are cut into
  passages. A change rebuilds the index.
- `tui.motion` is the motion of the terminal chat: `full`, `subtle`, or
  `off`. Absent, it is `full`, and `config` shows `motion full (default)` on
  its `tui` line. Any other value is refused, and the problem names
  `tui.motion`. It changes only what the screen draws: nothing stored or
  sent. For example, `"tui": {"motion": "off"}`.
  - `full`: while an answer is being written, a small indicator (`·`, `··`,
    `···`) moves at the start of the waiting line; the marker beside a new
    answer fades from the accent colour to its own over a few frames; and
    `pgup` and `pgdn` move the transcript in three short steps, ending where
    a direct jump would.
  - `subtle`: only the waiting indicator moves.
  - `off`: nothing moves. The waiting line keeps its sentence, without the
    indicator, and the page keys jump at once.

- `redaction.allow` is a list of regular expressions for values the secret
  scan may send as they are; see
  [Secret redaction](#secret-redaction). Absent, null, or empty, it allows
  nothing, and `config` shows `allow none (default)` on its `redaction`
  line; with patterns the line shows `allow 1 pattern` or `allow 2 patterns`,
  a count and never the patterns. The JSON form carries the `redaction`
  object with its `allow` list when the file sets the section, and no
  `redaction` key otherwise. For example,
  `"redaction": {"allow": ["AKIA[A-Z0-9]{9}EXAMPLE"]}`.
  - The list holds at most 100 patterns. Each is a string of 1 to 256 bytes
    in the syntax of Go's regular expressions, which run in time linear in
    the text; a look-ahead or a back-reference is not part of that syntax
    and is refused.
  - A pattern keeps a value only when it matches the whole of it: `AKIA`
    alone keeps nothing, and `AKIA[A-Z0-9]{16}` keeps every access key ID.
    `^` and `$` are not needed.
  - A `redaction` that is not an object, an `allow` that is not a list, an
    entry that is not a string, and a pattern that is empty, too long, or not
    valid are refused when the file is read, like any other invalid setting:
    `idxr config` exits with status 1, and with `--json` the document holds
    the `error`, a null `config`, and no `problems`. The message names
    `redaction.allow` and the position of the entry, as in
    `redaction.allow entry 2 is not a valid regular expression: missing closing )`.
    It never quotes a pattern.

The motion runs only while something moves; a still screen is never redrawn
on a timer. A terminal that reports no colour keeps the moving indicator and
draws the marker in its own colour at once. On a row too narrow for the
indicator and the whole waiting sentence, a shorter one is shown, so
`ctrl+c` stays in view.

### Writing the file

```sh
./idxr config set --folder ~/notes --chat local --local-model llama3.2
```

`config set` starts from the current file, or from the defaults when there
is none, lays the environment and then the flags over it, checks the result
as `config` does, and writes it. Settings that are not given keep their
value. An empty model flag (`--local-model ""`) clears that model, and an
empty `--ocr-language ""` clears the OCR language, which is `eng` again; any
other flag needs a value. The file is replaced in one step and has mode `0600`.

The folder is written into a workspace: the one `--workspace` or
`IDXR_WORKSPACE` names, or else the active one, and `active` does not change.
When the file holds no workspace, one named `default` is created and made
active. The environment is written too, as every other setting is:
`IDXR_WORKSPACE=work IDXR_FOLDER=~/w idxr config set` changes the `work`
workspace's folder to `~/w`. To add, rename, or remove a workspace, use
`idxr workspace`.

`config set` writes the global settings. The search and OCR flags and
variables change the global `search` and `ocr` sections and nothing else:
the settings a workspace sets for itself stay in its entry as they are, with
`--workspace` or without, and are never copied into the global sections,
also when no search or OCR flag is given at all. The warning about a
configuration that sends data out is about the global settings that were
written. See [Workspace settings](#workspace-settings).

Nothing is written, and the status is 1, when:

- a value is not valid;
- the folder does not exist, is not a folder, or contains idxr's own cache,
  configuration, or state directory, because idxr keeps its own files
  outside the folder it indexes;
- the folder is another workspace's folder;
- the workspace named does not exist;
- the file is not valid, or was written by a newer idxr.

The folder is written as an absolute path with symbolic links resolved, as
the setup screen writes it. The folders of the other workspaces need not
exist for a write: a drive that is away does not stop a change to another
setting.

### A configuration that sends data out

`config set` writes a remote backend when asked, and says:

```text
idxr: This configuration sends data off this machine to https://api.example.com/v1. Writing it confirmed nothing: index and ask refuse it until the setup screen has confirmed it for /home/you/notes. Run idxr --setup in a terminal for that.
```

Writing the file is not a confirmation, and neither is a variable. The
confirmation is recorded with the index by the setup screen only, for one
folder and one endpoint. Until then `index` and `ask` stop with status 1 and
send nothing, and `doctor` does not contact the endpoint. The same holds
when a variable or `config set` moves a confirmed configuration to another
endpoint or makes it send more. So a machine with no terminal at all can be
configured for the None and local backends, and not for a remote one.

`config` checks the values and the folder only. It contacts no model
service and does not read the keyring or the API key, so a remote
configuration with no key is reported as usable here; `doctor` reports the
missing key.

### The version of the file

The file records a `version`, now 2. A file of an older version is read as
it is and migrated in memory; the next write, by the setup screen, `config
set`, or `workspace`, records the version. Reading never writes, so
`./idxr config set` with no flags is the way to migrate a file in place. The
`configuration` line of `config` shows the version the file records, and says
`version 1, read as 2` when an older file was migrated in memory.

Version 2 holds a list of workspaces where version 1 held one `folder`. A
version 1 file's folder becomes one workspace named `default`, which is
active, and the `folder` key is removed at the next write; a `~` at its start
is expanded once. A file with no folder, or an empty one, becomes an empty
list. A `folder` that is neither text nor null stops the file from being
read, and the message quotes it. A file that already holds a `workspaces`
list keeps the list and drops the `folder`.

The upgrade changes nothing in the cache: the index is kept for the folder,
not for the workspace, so the same folder finds the same index before and
after. An older idxr refuses a version 2 file, because it is newer than the
version that idxr knows. To go back to an older idxr, restore a copy of the
version 1 file (or write `{"version": 1, "folder": "/home/you/notes"}` with
the other settings); its index still matches its folder.

A file with a newer version than this idxr knows is refused, with both
versions named, and is not written by anything: use the newer idxr. Keys
that this idxr does not know are kept through every write, at every level,
so an older idxr that reads the file ignores `version` and keeps it.

## Workspaces

A workspace is a name for a folder. The configuration keeps an ordered list
of them and names the active one, which the chat and the commands open. The
index is kept for the folder, as it always was, so a workspace is only a
label: renaming one changes no file, removing one deletes nothing, and adding
a folder again finds its index without reading the folder again.

```sh
./idxr workspace add work ~/work-notes
./idxr workspace list
```

```text
* default  /home/you/notes
  work     /home/you/work-notes
```

| Command | What it does |
| --- | --- |
| `idxr workspace list` | prints each name and folder; `*` marks the active one; writes nothing |
| `idxr workspace add NAME FOLDER` | adds a workspace; the first one added to an empty list is made active |
| `idxr workspace rename OLD NEW` | renames it; the active name follows; the folder and the index stay |
| `idxr workspace remove NAME` | takes it off the list; removing the active one makes the first remaining one active; nothing on disk is deleted |
| `idxr workspace use NAME` | makes it the active one |

A name is 1 to 64 ASCII letters, digits, `.`, `_`, or `-`, and starts with a
letter or a digit. Names are compared ignoring case, so `Work` and `work` are
one name, and the spelling stored is the one shown. Each workspace has its
own folder: `add`, `config set`, and the setup screen refuse a folder another
workspace names, compared as an absolute path with `.`, `..`, a trailing `/`,
and symbolic links resolved. `add` checks the folder as setup does: it must
exist, be a folder, and not hold idxr's own cache, configuration, or state
directory. It may not be, hold, or lie inside the mail folder either. `use`
refuses a workspace whose folder is missing, and the active workspace stays.

Each command reads the configuration file, changes the list, and writes the
file once, in one step, keeping keys this idxr does not know. With `--json`
it writes one document to standard output, with the list as it is after the
command:

```json
{"version":1,"command":"workspace","ok":true,"workspaces":[{"name":"default","folder":"/home/you/notes"},{"name":"work","folder":"/home/you/work-notes"}],"active":"default","error":""}
```

The status is 0 when it is done, 1 when the change cannot be made (the name
or the folder is refused, the name does not exist, or the file cannot be read
or written), and 2 for a usage error, including no subcommand.

A run selects a workspace without changing the active one. `index`, `ask`,
`related`, `doctor`, `config`, `contents`, and `watch` take `--workspace NAME`, and read
`IDXR_WORKSPACE`; the flag wins over the variable. A folder for one run, from
`--folder`, the argument of `index` or `watch`, or `IDXR_FOLDER`, wins over
both and is not saved; with `--workspace` on the same command line it is a
usage error, so one choice cannot silently replace the other. `contents` prints the index
of a workspace, so it refuses `--folder` and an argument even without
`--workspace`, and ignores `IDXR_FOLDER`. `related` reads the index of a
workspace too, and does the same; with `IDXR_FOLDER` set it still runs with
the workspace's own settings, its relevance floor among them.

In the chat, `ctrl+g` opens the workspace screen; the setup screen opens it
with the same key. `enter` makes the highlighted workspace active and opens
its folder: an answer being written is stopped, and the transcript, the
filters, and the question being typed are cleared, because their citations
belong to the other folder. When the choice cannot be written, the open
folder stays and the screen says why. `a` adds a workspace (a name, then a
folder; `ctrl+o` browses), `r` renames one, and `d` removes one after asking
for `y`. `esc` goes back without writing anything. The setup screen changes
the active workspace's folder and has no name field.

Model, credential, mail, Google, database, chunking, redaction, and interface
settings are global: one set for every workspace. The search and OCR
settings are global too, unless a workspace sets its own; see
[Workspace settings](#workspace-settings). A workspace whose folder is on a
drive that is away still loads; `config` reports it, `doctor` marks it `skip`
unless it is the one examined, and a run that selects it stops.

### Workspace settings

A workspace may set search and OCR settings of its own, so that one corpus
can use, say, the `unicode` tokenizer and Indonesian OCR while another keeps
the English tokenizer and another embedding model. They are two optional
objects in the workspace's entry in the configuration file:

```json
{
  "workspaces": [
    {"name": "default", "folder": "/home/you/notes"},
    {"name": "legal", "folder": "/home/you/legal",
     "search": {"mode": "hybrid", "embedding_model": "qwen3-embedding", "tokenizer": "unicode", "rerank": "off", "min_cosine": 0},
     "ocr": {"language": "ind+eng"}}
  ]
}
```

| Object | Keys | Replaces |
| --- | --- | --- |
| `search` | `mode`, `embedding_backend`, `embedding_model`, `remote_embedding_model`, `tokenizer`, `rerank`, `min_cosine`, `embedding_price_per_million` | the global `search` key of the same name |
| `ocr` | `language` | the global `ocr.language` |

They are set by editing the file. There is no flag, no variable, and no
`idxr workspace` subcommand for them, and the setup screen does not edit
them; `idxr workspace` still has only `list`, `add`, `rename`, `remove`, and
`use`. The chat, mail, Google, database, redaction, chunking, and interface
settings cannot be set per workspace, and neither can the endpoint address or
the credential.

- **Inherit by default.** A key that is absent, a key that is an empty
  string, and an object that is empty set nothing: the workspace uses the
  global value. Removing a key from the file makes the workspace inherit
  again.
- **Any other value replaces the global one**, for that workspace only. `0`
  and `"off"` are values: `"min_cosine": 0` is the automatic floor and
  `"rerank": "off"` turns re-ranking off for the workspace also when the
  global setting is another, and `"rerank": "on"` turns it on over a global
  `off`.
- **`null` is refused**, for an object and for a key: it is not a value, and
  it is not read as "inherit". So is a value of only white space.
- **The same rules as the global settings.** A value the global setting
  would refuse is refused here: an unknown tokenizer, mode, backend, or
  re-ranking value, a floor outside 0 to 1, a price outside 0 to 1000000, a
  model name or an OCR language that is not valid, a string where a number
  belongs, and the other way round.
- **Keys are matched ignoring case**, as everywhere in the file, and are
  written back in lower case. Two spellings of one key in one object, such as
  `"mode"` and `"Mode"`, are refused rather than one of them chosen. A key
  this idxr does not know is kept as it is spelled.

A mistake in any workspace, the selected one or not, stops the file from
being read, like any other invalid setting: the command exits with status 1,
and `idxr config --json` holds the `error`, a null `config`, and no
`problems`. The message names the workspace and the setting, as in
`workspaces: workspace legal: search.tokenizer "klingon" is not one of
english, unicode, trigram`, on one line of bounded length. Checking them
contacts no model service and reads no key.

The order, from the weakest to the strongest: the defaults, the global
settings of the file, the selected workspace's own settings, the environment,
the flags. The selected workspace is the one `--workspace` or
`IDXR_WORKSPACE` names, else the active one; for `idxr serve` and `idxr mcp`
it is the one a request names, else the one the server was started with,
else the active one. A variable such as `IDXR_TOKENIZER` therefore still
wins over a workspace's tokenizer for that run.

**A folder for one run uses the global settings.** `--folder`, `IDXR_FOLDER`,
the folder argument of `index` and `watch`, and a folder given to the
terminal chat name a folder, not a workspace, so no workspace's settings
apply, also when a workspace names that very folder and also in `idxr config
--workspace legal --folder DIR`, which shows the folder with the global
values. The index belongs to the folder, so such a run changes it to the
global tokenizer, embedding model, or OCR language, and the next run of the
workspace changes it back; each is a change as described below.

`idxr config` shows the values of the selected workspace on its `search` and
`ocr` lines; the `overrides` line names variables and flags only. `idxr config --json` holds the effective
values in `config.search` and `config.ocr`, and each workspace's stored
objects in `config.workspaces`; every `idxr workspace ... --json` document
holds them too, in the list as it is after the command. An object that sets
nothing is left out, and an explicit `0` or `"off"` is kept. `rename` keeps a
workspace's settings, `remove` drops them with the entry, and `add` starts
without any. `idxr config set` and the setup screen write the global
settings and keep these as they are.

Changing one of them is the change it would be as a global setting, for that
workspace's folder only: a changed tokenizer rebuilds the keyword index from
the stored passages at the next `idxr index`
([The keyword tokenizer](#the-keyword-tokenizer)), a changed embedding
backend or model embeds the folder again
([The embedding estimate](#the-embedding-estimate), which uses the
workspace's model and price), and a changed OCR language, or one that is
removed while the global language differs, reads the scanned PDFs again
([The OCR language](#the-ocr-language)). The other workspaces are not
touched. A workspace that is removed and added again for the same folder
finds its index; when its effective settings are then the ones the index
records nothing is read again, and otherwise the same rules apply.

A workspace whose own settings send text to the API endpoint, with `"mode":
"hybrid"` and `"embedding_backend": "remote"` over global settings that send
nothing, must be confirmed for its folder like any configuration that sends
data out: `index`, `ask`, the API, and the MCP server refuse it until then,
and the terminal chat shows the setup screen. The setup screen shows the
global choices; under them it names the active workspace's own settings and
says when they send the folder's text to the endpoint, so what is confirmed
is what was shown: the button does not confirm on a terminal too short to
show that warning with it, and when a workspace's settings were edited in
the file while the screen was open, the screen saves nothing, shows them,
and saves on the next try. A workspace that turns remote embeddings off, under
global settings that send, needs no confirmation and sends nothing. See
[What leaves the machine](#what-leaves-the-machine).

In the terminal chat, choosing a workspace on the workspace screen opens its
folder with its own settings at once, and switching to a workspace without
any uses the global ones again: nothing carries over from the workspace that
was open.

An idxr older than this one does not know these objects. It ignores them,
runs every workspace with the global settings, and keeps them in the file
when it writes it.

## The keyword tokenizer

Keyword search reads the notes and the question through a tokenizer, and the
tokenizer is a setting, `search.tokenizer`. There are three:

| Tokenizer | What matches | Use it for |
| --- | --- | --- |
| `english` (the default) | English words by their stem: "decide" finds "decided" and "decides". Case and diacritics are ignored. | notes in English |
| `unicode` | whole words exactly as written, in any language. Case and diacritics are ignored; nothing is stemmed. | notes in a language an English stemmer should not touch, such as Indonesian |
| `trigram` | any run of three or more characters, also inside a word: "arga" finds "harga". Case is ignored; diacritics are not. | substrings, prefixes and suffixes; quote an exact identifier or part number |

```sh
./idxr config set --tokenizer unicode
./idxr index
```

The tokenizer is part of the keyword index, so the index records the one it
was built with. When the setting differs from that record, the next
`idxr index`, or the next `idxr ask` that indexes first, rebuilds the keyword
index for the new tokenizer **from the passages it already holds**. No file
is read again and nothing is embedded again: every file is reported
unchanged, and the stored passages and embeddings are the same ones. The
rebuild is one transaction, so a question asked by another process meanwhile
is answered from the old keyword index or the new one, and an interrupted or
failed rebuild leaves the old one in place. The run says so on standard
error, also with `--quiet`, and in `warning` and `keyword_rebuilt` of the
JSON document; the chat shows a note:

```text
idxr: The keyword index was rebuilt for the unicode tokenizer.
```

A question is always read by the rules of the tokenizer the index records,
not of the setting. So after the setting changed and before a run,
`idxr ask --no-index` still answers by the old rules; the next run that
indexes switches. `idxr doctor` names the recorded tokenizer in the index
check, and the setup screen names the configured one and leaves it as it is
when it saves the other choices.

What the tokenizers do with a question:

- English stop words ("the", "what", "is") are left out of a question only
  with `english`. With the other two every word is searched, because "air" or
  "an" may be the word you asked about.
- With `trigram`, a word or a quoted phrase shorter than three characters is
  left out: a trigram index cannot match it. A question of nothing but such
  words finds nothing by keyword.
- A quoted phrase is kept by all three. With `trigram` it is a substring,
  searched as written: punctuation inside it is kept, so `"v1.2.3"` finds that
  version, and runs of whitespace count as one space.
- With `trigram`, an identifier without quotes is split at its punctuation,
  and a piece shorter than three characters is dropped. Quote an identifier
  or part number, such as `"v1.2.3"` or `"pkg/module.Run"`, to search it
  exactly.
- `trigram` ignores case and keeps diacritics, so "cafe" does not find
  "café". `english` and `unicode` ignore both.
- `trigram` stores many more terms than a word index. Expect a noticeably
  larger index and a slower rebuild on a large folder.
- Text written without spaces, such as Chinese or Japanese, is one word per
  unbroken run for `english` and `unicode`: `価格` does not find `この価格`.
  `trigram` finds any three characters in a row, so it finds `この価` in it,
  and still cannot find a two-character word such as `价格`.

An index written before this setting existed was built with `english`. It is
upgraded in place the first time it is opened for writing: the tokenizer is
recorded, and nothing is read, rebuilt, or embedded again. A build of idxr
from before the setting refuses an index this build has written, as it
refuses any index of a newer layout; it would otherwise search a `unicode` or
`trigram` index by the English rules without saying so.

## How passages are chosen

A search finds candidates: up to 60 by keyword and, with meaning-based
search, up to 60 by meaning, merged into one ranking by reciprocal rank
fusion. A passage is found by meaning only when its cosine to the question
reaches [the relevance floor](#the-relevance-floor). Copies of one document
are set aside first. Then, before any candidate becomes a source of an
answer, three things happen. The first always does; the second is a
setting; the third depends on the size of the section.

**Copies of one document count once.** A folder often holds the same
document more than once: a DOCX or EPUB original, a Markdown copy from
Google Docs, a PDF. Each is its own file, so the caps below would let every
copy in. When a file is indexed, idxr stores a small sketch of its text: the
words with case, punctuation, and white space ignored, cut into runs of 5
words, and summarized by 128 hashes. After the merge, the files of the
candidates are compared by their sketches, and two files whose runs of words
overlap by at least 80% are copies. The file with the best-ranked candidate
stays. Between files of equal rank, one outside `Web`, `Google Docs`,
`Drive PDFs`, and `Database` stays, then the first by path. A file joins a
group only when it is a copy of the file that stays, never through another
copy, so a chain of revisions does not pull in a file unlike the first one.
The passages of the other copies are set aside before the caps, before the
diversity order, and before re-ranking: they are not sources, they are not
offered to the re-ranking call, and they do not take a place among its 20
candidates. The API and the MCP server list them in `dropped`, in rank
order. A file of fewer than 100 words has no sketch and is never grouped,
and files that share only a heading or a paragraph of boilerplate are not
copies. Grouping works with keyword search alone and needs no embeddings. A
filter that names one file, such as `file:"notes/plan.pdf"`, searches only
that file, so it picks any copy. The numbers are fixed, like the caps.

**One section and one file cannot fill the answer.** The merged ranking is
walked best first, and at most 2 passages are kept from one section and at
most 3 from one file. A section is one heading's text in a Markdown file and
one page of a PDF. A passage over a cap is set aside: it is not a source, it
is not numbered or listed, and it is not sent to a model. The 6 best of what
is left are the passages of the answer. The caps are fixed; to read all of a
long section, open it in the source view.

**Near-duplicates give way.** The passages that are left are ordered by
maximal marginal relevance: the next passage taken is the one with the best
`0.7 × relevance − 0.3 × similarity`. Relevance is the merged score, scaled
from 0 to 1 over the candidates. Similarity is the highest cosine between
the passage and the ones already taken, from the embeddings stored in the
index, with a negative cosine counted as 0. So of two passages that say the
same thing, the more relevant one stays where it was and the other moves
behind passages that say something else. A passage without a stored
embedding has similarity 0: its rank alone places it. With keyword search
and no embeddings at all the order is the merged ranking, and the caps still
apply. If the stored embeddings cannot be read, the merged ranking is used
and the question is answered as usual.

**Re-ranking, when you turn it on.** It is off by default:

```sh
./idxr config set --rerank on
```

With `search.rerank` on and a chat model configured, idxr makes one extra
request to that chat model before the answer: the question and the candidate
passages, each cut to 600 characters, with the instruction to return their
numbers in order of usefulness. The candidates are the first 20 passages of
the merged ranking, before the section and file caps. The caps then apply to
the order the model returned, and the sources are the first 6 passages of
that order that pass them, in that order; the diversity order above is not
applied to it. So a passage the merged ranking put fourth in its file, which
the file cap would have set aside, is a source when the model ranks it above
one of the three, and that one is set aside in its place.
The request goes where the answer's request goes and to no other place, and
it can only reorder passages the search found; it adds none. When the caps
leave room, the search's own sources beyond the twenty follow and fill it.

The call is bounded. It orders at most 20 passages, it is given 2 minutes,
which a local model that is not loaded yet may need, and its reply is read
up to 16 KiB. A request is never sent past the model's context window: when
the 20 do not all fit, the call orders the first ones that do, and the rest
keep their place in the merged ranking behind them. The reply counts as an
order only when it names every passage it was shown exactly once. When the
call fails, takes longer, or returns anything else, the sources are the ones
the search chose, the merged ranking with the caps and the diversity order,
and the question is answered all the same. The chat then shows a note, and
`ask` writes a warning and one of three codes in `rerank_notice`:

| Code | The call |
| --- | --- |
| `timeout` | did not finish within 2 minutes |
| `failed` | was refused or broke off, after the usual retries, or the model's context window holds fewer than two of the passages, and nothing was sent |
| `unreadable` | returned something that is not an order of exactly these passages |

The note and the code are fixed words. Nothing the model or the endpoint
wrote in a failed call is shown or stored. Without a chat model the setting
does nothing. The request is not part of the prompt cost the answer shows,
and an API endpoint bills it as one more request.

**The model reads the section; the citation names the passage.** The index
records which section each passage was cut from. When the whole section is
at most 2000 characters, the prompt offers the section, with its heading and
its lines or page, in place of the passage, so a passage that starts in the
middle of an argument is read with what leads up to it. A longer section is
not cut down: the passage is offered as it is, and so is a passage of an
index that could not say which section it belongs to. A section is offered
once in a prompt: when two sources come from one section, the better one is
the section and the other is its own passage. The token budget
counts what is sent, so sections can mean fewer sources in a prompt; the
cost line shows how many.

The citation does not move. The number in the answer, the line in the list
of sources, and the `citations` of `ask --json` are the passage that was
found, with its own lines and text. The source view opens the file at the
section and marks the passage in it, so what the model read and what you
check are on one screen.

### The relevance floor

Meaning-based search returns a passage only when its cosine to the question
reaches a floor. A passage below it is not found by meaning, even when it is
the closest one, so a question about nothing in the notes finds nothing
instead of the nearest passage. A keyword match is not held to the floor.

Embedding models put their scores on different scales, so the floor follows
the model that produced the vectors in the index:

| Embedding model, by the start of its name | Floor |
| --- | --- |
| `nomic-embed-text` | 0.50 |
| `qwen3-embedding`, `qwen/qwen3-embedding` | 0.37 |
| any other | 0.40 |

The name is compared without regard to case, and the longest matching start
decides. The model is the one the index records, not the one the
configuration names: after the embedding model is changed and before the
next `idxr index`, the index still holds the old model's vectors, and those
are not scored at all; see [The index over time](#the-index-over-time).

To set the floor yourself, for a model that is not in the table or a corpus
that needs another value:

```sh
./idxr config set --min-cosine 0.35
```

The setting is `search.min_cosine`, also `IDXR_MIN_COSINE`: a number from 0
to 1. Above 0 it is the floor whatever the model; `--min-cosine 0`, the
default, makes it follow the model again. `idxr doctor` names the floor in
use, the model it belongs to, and whether it came from the setting, the
table, or the default; see [Checking the machine](#checking-the-machine).

**How the table was measured.** `testdata/calibration` holds twelve short
notes in English, Indonesian, and Chinese. Each has a paraphrase that shares
no word with it, so only its meaning can find it, and a question about
nothing in the corpus. A floor sits above the highest score of an unrelated
question and below the lowest score of a paraphrase, by 0.02 at least:

| Model | Lowest paraphrase | Highest unrelated | Floor | Measured |
| --- | --- | --- | --- | --- |
| `nomic-embed-text`, English | 0.578 | 0.466 | 0.50 | 2026-12-11 |
| `qwen/qwen3-embedding-8b`, all three languages | 0.437 | 0.312 | 0.37 | 2026-12-11 |

The records are in `internal/search/calibration.go`, and a unit test fails
when a floor is moved outside them. `make live` measures the local models
again, and `IDXR_LIVE_REMOTE=1 go test ./internal/search -run
TestLiveCalibration` the embedding model of the configured API endpoint; it
sends the calibration corpus and its questions there and nothing else.

Two limits were found and are recorded, not hidden:

- **`nomic-embed-text` does not separate Indonesian or Chinese.** It was
  trained on English. In those languages a question about nothing in the
  notes scores up to 0.77 against a passage of the same language, above real
  paraphrases at 0.61, so no floor fits: unrelated questions find passages,
  and the 0.50 floor is the one that separates English. For notes in other
  languages use a multilingual embedding model.
- **The 0.40 default is not measured.** It is a middle value for a model
  whose scale is not known. If such a model returns passages for questions
  the notes do not cover, raise `search.min_cosine`; if it misses passages
  that say the answer in other words, lower it.

### Follow-up questions

A question is searched together with the two questions before it, newest
first and each once, so "who is the chairman?" after "what is ikagai?" is
searched as "who is the chairman? what is ikagai?", and "and the secretary?"
after both still names the organisation. They are the questions of the same
two exchanges the prompt carries. The chat uses the last two questions of
the transcript, whatever they ended as, and `idxr ask --session` the last two
of the stored conversation. Filters are taken from the current question
only. The text that is embedded is cut at 6000 characters, and the current
question comes first, so it is what is kept.

Whether a follow-up finds its answer still depends on the ranking. In the
case this was built for, the name of the chairman is a row of a table, the
question says "chairman" and the table says "Ketua", and the merged ranking
puts three other passages of the same page ahead of the table. The file cap
then sets the table aside. **With re-ranking on, the model sees the table
among the candidates, ranks it first, and the answer cites it. With
re-ranking off, the answer says the notes do not name a chairman.** That is
a known limit: a follow-up whose answer the merged ranking puts past a cap
needs `search.rerank` on.

Earlier questions can also pull in passages about what was asked before.
Only two are used. The earlier answers travel with the prompt as context, but
without their citation numbers: those numbers belong to the sources of their
own turn, and the current prompt numbers its sources again. The model is told
to answer the current question from its sources.

## Narrowing a question

A question searches the whole folder. To keep it inside a part of the
folder, write filters in the question, in the chat or with `ask`:

| Filter | Value | Keeps the passages |
| --- | --- | --- |
| `folder:` | a path prefix, such as `folder:projects/alpha` | whose file is that path or below it |
| `file:` | an exact path, such as `file:"projects/alpha/plan.md"` | of that one file |
| `kind:` | `markdown`, `md`, `pdf`, `text`, `txt`, `html`, `docx`, or `epub` | of files of that kind; `md` is `markdown` and `txt` is `text` |
| `heading:` | a part of a heading, such as `heading:pricing` | whose heading path contains it |
| `section:` | a whole heading path, such as `section:"Pricing / Decision"` | whose heading path is exactly that; `section:""` is the text before the first heading |
| `after:` | a date, `YYYY-MM-DD` | of files changed on or after that date |
| `before:` | a date, `YYYY-MM-DD` | of files changed before that date |

```text
folder:projects/alpha kind:md what did we decide about pricing
heading:"Release plan" after:2026-01-01 before:2026-02-01 who signed off
file:"projects/alpha/plan.md" heading:pricing what is the floor
file:"projects/alpha/plan.md" section:"Pricing / Decision" what does it say
```

- **Where a filter is.** A field name, in any case, followed by a colon, at
  the start of the question or after a space. Anywhere else it is text:
  `https://host/kind:pdf` is a word, and so is a filter inside a quoted
  phrase, such as `"folder:notes"`.
- **Values.** A value ends at a space, or at one of `, . ; : ! ? ) ] } "`
  where the word ends, as in `folder:notes, what was decided`. A value that
  holds a space or one of those characters is quoted: `folder:"My Notes"`,
  `folder:"notes/v1.2"`, `folder:".obsidian"`. Written bare, such a value is
  refused rather than cut short. A file name nearly always holds a dot, so
  a `file:` value is nearly always quoted. The quotes are not part of the
  value. Inside them, `\"` is a quote and `\\` is a backslash, so a path or
  a heading that holds a quote can be written: `file:"the \"big\" plan.md"`.
  Nothing else is an escape: a backslash before any other character is a
  backslash, so `folder:"C:\notes"` reads as written, and a bare value has
  no escape at all. A quoted value that ends in an unfinished escape, as in
  `file:"plan.md\"` with nothing after it, is refused. A value is one line:
  a line break typed inside the quotes becomes part of the value, which then
  matches nothing. In a shell, quote the whole
  question with single quotes so the double quotes reach idxr:
  `./idxr ask 'folder:"My Notes" what is due'`.
- **Repeating.** Two `folder`, `file`, `kind`, `heading`, or `section` values
  are alternatives: `kind:md kind:pdf` keeps both kinds, and two `file` values
  keep both files. Different fields all apply. Of two
  `after` dates the later counts, and of two `before` dates the earlier. A
  question takes at most 16 values of one field.
- **Folders** are compared with the path as the index stores it, relative to
  the indexed folder, with `/` between the parts, and with case:
  `folder:notes` keeps `notes/a.md` and `notes/2026/b.md`, and not
  `notes-old/c.md` or `Notes/d.md`. A trailing `/` is ignored.
- **Files** are one path each, whole and exact: the path as the index stores
  it, relative to the indexed folder, with `/` between the parts, and case
  for case. `file:"notes/plan.md"` keeps that file and no other: not
  `notes/plan.md.bak`, not `Notes/Plan.md`, and not a folder named
  `notes/plan.md`. `file:notes/plan` without the extension is another path
  and finds nothing; `folder:` is the filter for a prefix. The value is used
  as written: nothing is trimmed, and no `./` or trailing `/` is dropped.
  `idxr contents` prints the paths, and the contents screen writes the filter
  for you; see [Contents](#contents). A file and a heading combine:
  `file:"notes/plan.md" heading:pricing` is that file's passages under a
  heading path that holds `pricing`. A file and a section combine:
  `file:"notes/plan.md" section:"Pricing / Decision"` is that file's
  passages under that whole heading path.
- **Sections** are whole heading paths as the index stores them, the same
  text the contents screen shows, compared case for case. `section:"Pricing
  / Decision"` keeps that section and no other: not `Pricing` above it, not
  `Pricing / Decision notes`, and not `Pricing / Decision / Budget`.
  `section:""` is the text before a file's first heading. Use `heading:` for
  a part of a heading path.
- **Headings** are compared without case for the letters A to Z only; other
  scripts are compared as written.
- **Dates** are the file's modification time, which the index already
  records: when the file last changed in the folder, not a date written in
  the document. A mail file therefore carries the time `idxr mail sync`
  wrote it, not the date of the message. A date is a calendar date in your
  local time zone, and it starts at the first moment of that day; where a
  daylight-saving change skips midnight, at the first moment after the gap,
  and where the zone skipped the whole date, at the start of the next one.
  `after:2026-01-01 before:2026-02-01` is January. An `after` date later
  than the `before` date is refused.
- **What the model sees.** The filters are taken out of the question. The
  search uses the words that are left; the model, the re-ranking call, and
  the conversation history get the question without them. The chat keeps
  the question as you typed it and shows the active filters in a line below
  the conversation. `ask` writes a line such as
  `idxr: Filters: folder:projects/alpha kind:markdown.` on standard error,
  even with `--quiet`, and `ask --json` carries them in `filters`.
- **Refused.** An unknown kind, a date that is not `YYYY-MM-DD` or not a
  date, an empty value, a bare value with punctuation inside it, a quoted
  value with no closing quote or one that ends inside an escape, and a question
  of filters with no other word are refused with a message that names the
  filter, before anything is searched or sent. `ask` exits with status 2.
- **Follow-up questions** do not keep the filters of the question before:
  repeat them in each question that needs them.

Both searches apply the filter before they rank, so the best passages of
the part you asked about are found, and not only the ones that would have
been near the top of the whole folder. Keyword search adds the filter to its
query. Meaning-based search cannot use the approximate index for a filtered
question, so it reads and scores the embedding of every matching passage
exactly, whatever the size of the folder, reading them from the index file
a page at a time. A narrow filter is fast; a broad one, such as `kind:md`
over a large folder of notes, reads nearly every embedding on each question
and can be slower than an unfiltered question that the approximate index
answers. The result is exact in both cases.

## Contents

A workspace that has grown is hard to question when you cannot see what is
in it. The index already records every file and every heading, so idxr shows
it as a table of contents: folders, the files in them, and the sections of
each Markdown file. A file of another kind is one row. It reads the index and nothing else: no file of the
folder is opened to draw it, no model is used, and nothing is written.

### The contents screen

In the chat, `ctrl+o` opens the contents screen for the workspace that is
open. The title names the workspace and counts its files and sections.

```text
 idxr · contents · default · 6 files · 9 sections
  / search paths and headings
────────────────────────────────────────────────────────────────────────────
> ▾ projects/  2 files, 5 sections
    ▾ deploy.md  3 sections
      · Deploy checklist  lines 1–4
      · Deploy checklist / Health check  lines 5–15
      · Deploy checklist / Rollback  lines 16–23
    ▸ meeting.markdown  2 sections
    paper.pdf  3 pages
  ▸ pricing.md  4 sections
    scan.pdf  no text
────────────────────────────────────────────────────────────────────────────
 ↑/↓ move · ←/→ fold · enter open · a ask · / search · esc back
```

- **The tree.** Folders come first, then files, each by name without case. A
  folder row counts the files and the sections below it, at any depth. A
  Markdown file row counts its sections, which are listed in file order by
  their heading path, as in `Pricing / Decision`, with their lines. A PDF is
  one row with its page count: its pages are not listed. A text, HTML, DOCX,
  or EPUB file is one row that says `document`: its headings, paragraphs,
  and chapters are not listed. A file that
  produced no text is still listed, with the reason in place of a count: `no
  text`, `unreadable`, or `too large`. Text before the first heading of a
  file is the section `(no heading)`.
- **Folding.** Everything is folded when the screen opens. `right` unfolds a
  folder or a file and `left` folds it; `left` on a row that is already
  folded, or on a section, moves to the row that holds it. `enter` folds or
  unfolds a folder.
- **Searching.** `/` moves the keyboard to the search line. The tree narrows
  as you type, to the files whose path holds the text and the sections whose
  heading path holds it, without case for the letters A to Z. The folders
  and the file that hold a match are shown, unfolded. `enter` keeps the line
  and returns to the tree, `esc` clears it, and `ctrl+u` clears it and keeps
  typing. Clearing the line brings back the folding and the selection from
  before the search. A line that matches nothing says so.
- **Opening.** `enter` on a section opens the source view at that section,
  on a Markdown file at its first section, on a PDF at page 1, on an EPUB at
  chapter 1, and on a text, HTML, or DOCX file at its top. The view
  shows the file as it is now, with the section's lines marked. It is not a
  citation: there is no citation number, no copy of a citation, and no
  notice that the file changed since it was indexed. `e` opens the file in
  your editor, and `esc` returns to the tree with the same row selected. A
  file with no text has nothing to open: the screen says its status instead.
- **Asking.** `a` writes a question about the selected row in the question
  field and returns to the chat with the cursor after the words. It is not
  sent: change the words to what you want to know, then press `enter`.

  | Row | The field holds |
  | --- | --- |
  | a folder | `folder:projects/alpha what is in this folder?` |
  | a file | `file:"notes/plan.md" what does this say?` |
  | a section | `file:"notes/plan.md" section:"Pricing / Decision" what does this say?` |

  The filters are the ones of [Narrowing a question](#narrowing-a-question):
  a value with a space or punctuation is quoted, and a quote or a backslash
  inside it is written `\"` or `\\`. A section with no heading is asked
  about with `section:""`. With keyword search alone, the words must be
  words of the notes: `what does this say?` shares none with most files and
  finds nothing, so replace it. What was in the field before is recalled with
  `up`. A name the field cannot hold exactly, one with a line break or of
  more than 2,000 characters with the words, is not written, and the screen
  says so.
- **The mouse.** The wheel scrolls the tree. A click on a folder or a file
  row selects it and folds or unfolds it; a click on a section selects it. A
  double click on a file or a section opens it, as `enter` does; the second
  click of a double click on a folder does not fold it again. The scrollbar
  pages when its track is clicked and scrolls when its thumb is dragged. The
  terminal reports single clicks only, so two clicks on one row within half
  a second are a double click.
- **What it shows.** The tree is read once, when the screen opens, from the
  index as the last indexing run left it. A file added since is not in it
  until the folder is indexed again, with `ctrl+r` in the chat, and the
  screen is opened again. An index with no file says so and names
  `idxr index`. Opening the screen does not stop an answer that is being
  written, and closing it, with `esc` or `ctrl+o`, leaves the question field
  and the conversation as they were.

### The contents command

`idxr contents` prints the same tree without a terminal:

```sh
./idxr contents
```

```text
projects/  (2 files, 5 sections)
  deploy.md  (3 sections)
    Deploy checklist  (lines 1-4)
    Deploy checklist / Health check  (lines 5-15)
    Deploy checklist / Rollback  (lines 16-23)
  meeting.markdown  (2 sections)
    Standup notes  (lines 1-6)
    Standup notes / Action items  (lines 7-11)
paper.pdf  (3 pages)
pricing.md  (4 sections)
  Pricing  (lines 1-4)
  Pricing / Decision  (lines 5-10)
  Pricing / Floor  (lines 11-16)
  Pricing / Open questions  (lines 17-20)
scan.pdf  (no text)
tiny.md  (no text)
```

A row is indented two spaces per level and ends with its count in brackets.
`--depth N` prints N levels: 1 is the top entries, 2 adds what is in them.

```sh
./idxr contents --depth 1
```

```text
projects/  (2 files, 5 sections)
paper.pdf  (3 pages)
pricing.md  (4 sections)
scan.pdf  (no text)
tiny.md  (no text)
```

With `--json` the tree is one document on one line, and always whole:
`--depth` with `--json` is a usage error.

```sh
./idxr contents --json
```

```json
{"version":1,"command":"contents","ok":true,"workspace":"default","folder":"/home/you/notes","nodes":[{"type":"folder","name":"projects","path":"projects","files":2,"sections":5,"children":[{"type":"file","name":"deploy.md","path":"projects/deploy.md","kind":"markdown","status":"ok","pages":0,"children":[{"type":"section","name":"Deploy checklist","file":"projects/deploy.md","heading":"Deploy checklist","first_line":1,"last_line":4,"page":0}]}]},{"type":"file","name":"paper.pdf","path":"paper.pdf","kind":"pdf","status":"ok","pages":3,"children":[]}],"error":""}
```

The example is shortened to one section and two top entries. Every node has
`type` (`folder`, `file`, or `section`) and `name`. A folder has `path`,
`files` and `sections`, which count everything below it, and `children`. A
file has `path`, `kind` (`markdown`, `pdf`, `text`, `html`, `docx`, or
`epub`), `status` (`ok`, `no_text`, `unreadable`, or `too_large`), `pages`
(the pages of a PDF, and 0 for every other kind), and `children`, its
sections, which only a Markdown file has. A section has `file`, `heading` (the heading path, and `""` for
text before the first heading, whose `name` is `(no heading)`),
`first_line`, `last_line`, and `page` (0: the sections are a Markdown
file's). A `path` and a `file` are the values the `file:` filter takes, and a
folder's `path` the value of `folder:`. A failure, a usage error included,
still writes the document, with `ok` false, `error` set, and `nodes` empty.

The command uses the active workspace; `--workspace NAME` or
`IDXR_WORKSPACE` selects another, and the active one stays as it is. It has
no `--folder`, takes no argument, and ignores `IDXR_FOLDER`: a folder given
for one run is not a workspace. `./idxr contents --help` shows all of this in
the terminal.

The same document is what `GET /v1/contents` of the local API and the
`contents` tool of the MCP server return; see
[The local API and the MCP server](#the-local-api-and-the-mcp-server). There
a failure is an error and not a document.

- **It only reads.** The index is opened as a file that is not written: no
  lock is taken, nothing is created next to it, and nothing in the folder,
  the configuration, or the state directory changes.
- **It runs no indexing.** The tree is what the last `idxr index` made of
  the folder. Run `./idxr index` first to see a file that was added since.
- **It opens no model and sends nothing,** so a workspace whose remote model
  was not confirmed on this machine is still listed; `ask` would be refused.
- **An index it cannot read is reported and left as it is.** No index yet,
  an index of an older idxr, and an index with a write-ahead log pending,
  which means another run is writing it or an indexing run was interrupted,
  each name `idxr index`, which makes, upgrades, or finishes it. A damaged
  index names `idxr cache remove`. The command repairs nothing, because a
  repair writes.
- **The tree goes to standard output,** and a warning or an error to standard
  error. An index with no file prints no row, says so on standard error, and
  exits 0.

Exit status: 0 the tree was printed; 1 the configuration, workspace, folder,
or index cannot be used; 2 usage error, such as `--folder`, an argument, a
`--depth` that is not a positive number, or `--depth` with `--json`; 130 or
143 interrupted.

## Related notes

A cited passage is a place to start from, not only the support of one
answer. idxr finds the notes nearest to it: the best passage of each of at
most six other files, nearest first. The index already holds what this
needs, so nothing is embedded, no model is asked, and nothing is sent or
written.

- **By meaning, from the stored embeddings.** When the index holds an
  embedding for the cited passage, that stored vector is compared with the
  stored vectors of every passage of every other file, by cosine similarity,
  and a passage below the relevance floor is left out; see
  [The relevance floor](#the-relevance-floor). The floor is the one of the
  model the index was embedded with, or `search.min_cosine` when it is set,
  globally or for the workspace. The embedding model that is configured now
  is not looked at: it need not be the one the index was embedded with, need
  not be running, and need not be configured at all.
- **By keyword, when there is no usable embedding.** A keyword-only
  workspace, a passage that was never embedded, and embeddings that cannot
  be read fall back to the words of the passage, searched for with the
  tokenizer the index records; see
  [The keyword tokenizer](#the-keyword-tokenizer). The mode is then
  `keyword`, and a notice says why. A passage with no searchable word has no
  related note, and the notice says that.
- **Never the cited file, and one passage for each file.** The cited file is
  left out before anything is counted, so its own sections never crowd the
  list out. At most 60 candidates are examined, in rank order; a file is
  listed with the best of its passages; equal scores are in the order the
  passages were indexed.
- **A part of the folder without embeddings is said.** When only some
  passages are embedded, those are ranked, and a notice names how many.

### The related screen

With the transcript focused (`tab`) and a source selected (`j` / `k`), `R`
opens the related screen for that citation. In the source view of a
citation, `R` opens it for the citation on screen. The screen names the
cited source and the mode, shows the notice when there is one, and lists the
related notes: the rank, the path, and the section and the locator.

- **Keys.** `up` and `down`, or `k` and `j`, move; `pgup` and `pgdn` move a
  page; `home` and `end` go to the first and the last note. When the list is
  longer than the screen, a scrollbar is on the right, and the mouse wheel
  scrolls it. `enter` opens the selected passage in the source view. `esc`
  returns to where the screen was opened from, the transcript or the source
  view, with the citation that was selected still selected.
- **A related passage is not a citation.** Its source view marks the passage
  in the file, as a citation's does, and says when the file has changed
  since it was indexed. It has no citation number: `e` opens the file in
  the editor and the scroll keys work, `y` copies nothing, and `R` does
  nothing. `esc` returns to the list. To follow a related note further, ask
  about it.
- **It reads while it lists.** The lookup runs while the screen says it is
  reading the index; `esc` cancels it and returns. An answer that is being
  written goes on.
- **Stored conversations.** A citation of a stored conversation is looked up
  by its place. When the place holds one passage, the list is the same as
  for a new citation. A page of a PDF or a chapter of an EPUB that holds
  several passages is not one passage: the screen says so and lists
  nothing. A place the index no longer holds is said to be gone.
- **Where it does nothing.** With no source selected, in a source view the
  contents screen opened, and in the source view of a related passage, `R`
  does nothing and says nothing.

### The related command

`idxr related` prints the same list without a terminal. The passage is named
as a citation names it: `--path` is its file, and at least one locator flag
says where in the file it is.

```sh
./idxr related --path pricing.md --heading "Pricing / Floor"
```

```text
[1] projects/meeting.markdown lines 7-11 Standup notes / Action items
[2] paper.pdf page 1
[3] projects/deploy.md lines 5-15 Deploy checklist / Health check
```

Each line is one related note: its rank, its path, its locator, and its
section when it has one. The example folder has no embeddings, so the notes
were matched by keyword, and the command says so on standard error:

```text
idxr: Related notes were matched by keyword: the index holds no embeddings.
```

With `--json` the result is one document on one line:

```sh
./idxr related --json --path pricing.md --first-line 11
```

```json
{"version":1,"command":"related","ok":true,"workspace":"default","mode":"keyword","notice":"Related notes were matched by keyword: the index holds no embeddings.","source":{"path":"pricing.md","kind":"markdown","heading":"Pricing / Floor","locator":"lines 11-16","first_line":11,"last_line":16,"page":0,"char_start":236,"char_end":407,"text":"## Floor\n\nThe floor exists because small accounts cost more to support than they pay.\nFinance modelled three floors and the twenty dollar floor lost the fewest\naccounts.\n\n"},"related":[{"number":1,"path":"projects/meeting.markdown","kind":"markdown","heading":"Standup notes / Action items","locator":"lines 7-11","first_line":7,"last_line":11,"page":0,"char_start":172,"char_end":275,"text":"Action items\n------------\n\n1. Write the retrieval benchmark.\n2. Ask finance about the annual discount.\n"}],"error":""}
```

The example is shortened to one related note. `source` is the passage the
flags name, and `related` the related notes in rank order, a list also when
it is empty. A passage has `path`, `kind`, `heading`, `locator`,
`first_line`, `last_line`, `page`, `char_start`, `char_end`, and `text`; a
related note has those and `number`, from 1, and no score. `mode` is
`meaning` or `keyword`, and `notice` is why keywords were used, or that only
a part of the folder is embedded, and `""` otherwise. A failure, a usage
error included, still writes the document, with `ok` false, `mode` empty,
`source` null, `related` empty, and `error` set.

| Flag | Meaning |
| --- | --- |
| `--path FILE` | the file the passage is in, relative to the workspace folder, with forward slashes; required |
| `--kind KIND` | the kind of the file: `markdown`, `pdf`, `text`, `html`, `docx`, or `epub` |
| `--heading PATH` | the heading path of the passage, such as `"Pricing / Floor"`; `""` is the text before a file's first heading |
| `--first-line N`, `--last-line N` | the first and the last line of the passage, or paragraph of a Word document |
| `--page N` | the page of a PDF passage, or the chapter of an EPUB passage |
| `--char-start N`, `--char-end N` | the character range of the passage in its file |
| `--workspace NAME` | the workspace, instead of the active one |
| `--json` | write one JSON document |

The values are the ones a citation of `idxr ask --json`, a hit of the API,
and a row of `idxr contents` carry; a locator in words, such as `lines
11-16`, is never parsed. Exactly one stored passage must match the path and
every flag given. When more than one does, the command says so and exits
with 2: give more flags.

The command uses the active workspace; `--workspace NAME` or
`IDXR_WORKSPACE` selects another, and the active one stays as it is. It has
no `--folder`, takes no argument, and ignores `IDXR_FOLDER`: a folder given
for one run is not a workspace, and the workspace's own settings, its
relevance floor among them, apply also while the variable is set.
`./idxr related --help` shows all of this in the terminal.

The same document is what `POST /v1/related` of the local API and the
`related` tool of the MCP server return; see
[The local API and the MCP server](#the-local-api-and-the-mcp-server). There
a failure is an error and not a document.

- **It only reads.** The index is opened as a file that is not written: no
  lock is taken, nothing is created next to it, and nothing in the folder,
  the configuration, or the state directory changes.
- **It runs no indexing.** The related notes are those of the folder as the
  last `idxr index` left it. Run `./idxr index` first to relate to a note
  that was added since.
- **It opens no model and sends nothing,** so a workspace whose remote model
  was not confirmed on this machine is still answered; `ask` would be
  refused.
- **An index it cannot read is reported and left as it is.** No index yet,
  an index of an older idxr, and an index with a write-ahead log pending
  each name `idxr index`; a damaged index names `idxr cache remove`. An
  index another run wrote while it was read is said, and the command is run
  again.
- **The notes go to standard output,** and a notice or an error to standard
  error. A passage with nothing related prints no row, says so on standard
  error, and exits 0; with `--json` the document has an empty list and
  nothing is written to standard error.

Exit status: 0 the lookup ran, also when it found nothing; 1 the
configuration, workspace, folder, or index cannot be used, or no passage
matches; 2 usage error, such as `--folder`, an argument, no `--path`, no
locator flag, a value that is not a whole number, or more than one matching
passage; 130 or 143 interrupted.

## The token budget

A chat model reads a fixed number of tokens at once: its context window. The
prompt idxr sends, with the rules, the question, the previous exchanges, and
the passages, has to fit in it together with the answer. idxr sizes each
prompt to the window instead of sending it and hoping.

**The window.** idxr takes the first of these that gives a number:

1. `chat.context_tokens`, when it is above 0. An explicit number wins, for a
   local model and for a remote one.
2. The local service. idxr asks Ollama to describe the model and reads its
   context length. This is one request to the service on this machine, made
   once per run before the first question, and given up after five seconds.
3. A small table of known API models, by the start of the name: `gpt-4o`,
   `gpt-4.1`, `gpt-4-turbo`, `gpt-4`, `gpt-3.5-turbo`, and `claude-`. It
   applies to the API endpoint only.
4. 8192 tokens, when nothing is known.

`idxr doctor` shows the window and which of the four it came from. The table
is a convenience and goes out of date; for a model it does not list, set the
number:

```sh
./idxr config set --context-tokens 32768
```

`--context-tokens 0` goes back to automatic.

**The answer reserve.** A quarter of the window is kept for the answer, never
less than 512 tokens and never more than 4096. The model is asked to stop at
that size: `num_predict` for the local service and `max_tokens` for the API
endpoint, so what a remote question can cost is known before it is sent. The
local service is also given the window itself, as `num_ctx`.

**What goes in.** The rules and the question are counted first and always go
in. Of the room that is left after the reserve, the previous exchanges may
use a quarter: the newest first, and an exchange that does not fit is left
out with every older one. The passages take the rest, best first. The first
passage that does not fit ends the list; a passage is never cut to fit. When
the history leaves no room for even the best passage, the oldest exchanges go
until it fits.

**Dropped passages are not sources.** A passage the prompt had no room for
is not numbered, cannot be cited, and is not listed, in the chat or by `ask`.
The answer is about the passages the model read, and the cost line says how
many of the ones the search returned those were. The count of the ones left
out, `sources_dropped` in `ask --json`, is about the token budget only. The
passages the search set aside under its section and file caps are not in
either number, and neither are the passages of a file set aside as a copy
of a better-ranked one; see [How passages are chosen](#how-passages-are-chosen).

A source can be the whole section its passage sits in. The budget counts
the section then, because that is what is sent.

**No room.** When the window is so small that the rules, the question, and
the reserve leave no room for the best passage, the model is not called. The
passages below it are dropped without being tried, and the chat says so, and
`ask` exits with status 3 and `outcome` `no_room`. Set a larger window or
choose another model.

**The cost.** Every answer shows it, after the text and above the sources:

```text
· Prompt: about 1,234 of 131,072 tokens; answer reserve 4,096; sources 4 of 6.
```

`ask` writes the same line to standard error (not with `--quiet`) and puts
the numbers in its JSON document.

**The counts are estimates.** idxr has no tokenizer for any model. It counts
one token for every three letters and spaces, one for every digit and every
ASCII punctuation mark, and one and a half for every other character, which
is above what the models count for prose in English, Indonesian, Chinese,
Japanese, Korean, and other languages, and for emoji. That is why the line
says "about". See [Limits](#limits) for the text it counts too low.

## The embedding estimate

Meaning-based search needs an embedding of every passage. A new folder, a
rebuilt index, and above all a change of the embedding model send the whole
corpus to the backend: embeddings of two models cannot be compared, so a
change of model discards every stored one. On a large folder that takes a
long time and, with a remote backend, money. So before the first embedding
request a run says what it is about to do, in one sentence:

```text
idxr: Embedding 48,210 passages: about 9,655,400 tokens, about 1h 24m, about $0.19.
```

`idxr index` and `idxr ask` write it to standard error, before the first
request and before any `embedded ... of ...` progress line. It is a result
and not progress, so `--quiet` does not hide it. The indexing screen of the
chat shows the same sentence while it embeds, and `idxr index --json`
carries the numbers in `embedding`:

```json
{"passages":48210,"tokens":9655400,"seconds":5040,"cost_usd":0.193108,"price_per_million":0.02,"remote":true}
```

A run with nothing to embed writes no estimate, and `embedding` is `null`.

**The passages** are the ones without an embedding, counted after a change
of model has discarded the old ones. So a change of model counts the whole
corpus. Embeddings are stored batch by batch, and a run that stops, because
it was interrupted or the backend failed, keeps what it stored: the next run
sends only what is still missing, and its estimate covers only that.

**The tokens** are counted as for a prompt; see
[The token budget](#the-token-budget). The count is an estimate, above the
model's own for prose, which is why the sentence says "about".

**The time** comes from a rate idxr measured on this machine. After an
embedding run that completed and embedded at least 8 passages, the index
records the passages per second it achieved, with the model and the backend.
A later estimate divides by that rate, and only when the model and the
backend are the same. So the first run with a model says `time unknown`:
there is no measurement yet, and a made-up rate would be worse than none.
The same holds after a change of model, until the new model has run once. A
run that was interrupted, whose backend failed, or that embedded fewer than
8 passages records nothing and leaves the earlier rate as it was. The rate
is a planning figure and can be stale: a slow network or a busy provider
changes it, and the progress lines show the real pace. It is kept in the
index, so removing the index forgets it.

**The cost** is shown for a remote embedding backend when you have set its
price, in US dollars per million tokens:

```sh
./idxr config set --embed-price 0.02
```

The setting is `search.embedding_price_per_million`, also `IDXR_EMBED_PRICE`;
`--embed-price 0` unsets it. idxr has no table of prices and no other
currency: take the number from your provider. The cost is the tokens times
the price, divided by a million. It is written with two decimals from one
cent, with four below that, and as `less than $0.0001` below that, so a real
cost is never shown as nothing. The price changes only the estimate: nothing
that is stored or sent depends on it.

What the sentence says about the cost depends on the backend:

| Embedding backend | Price | The sentence ends |
| --- | --- | --- |
| local | any | `no cost` |
| remote | not set | with the time; it names no cost |
| remote | set | `about $0.19` |

A price of 0 means "not set", not "free". A remote backend without a price
still bills per token: the estimate names the tokens so you can work the cost
out, and it does not say `no cost`. A price that is set while the backend is
local is not used, and the document then has 0 for both `cost_usd` and
`price_per_million`.

There is no confirmation prompt: the run states the estimate and goes on.
Interrupt it if the figure is not what you want; what was already embedded
is kept. See [Limits](#limits) for how far the figures can be off.

## Document formats

Beside Markdown and PDF, idxr indexes plain text, saved HTML pages, Word
documents, and EPUB books. Each is read by its extension, turned into a
canonical text, cut into passages by its own structure, and cited by the
place its format has:

| File | Kind | Cut at | A citation names |
| --- | --- | --- | --- |
| `.md`, `.markdown` | `markdown` | each heading | `lines 14-38` |
| `.pdf` | `pdf` | each page | `page 12` |
| `.txt` | `text` | the whole file | `lines 14-38` |
| `.html` | `html` | each heading | `Guide / Install, characters 128-272` |
| `.docx` | `docx` | each paragraph | `paragraph 4, characters 105-146` |
| `.epub` | `epub` | each chapter | `chapter 3, characters 1-65` |

A passage never holds text of two headings, paragraphs, or chapters. One
that is longer than the passage size is cut into overlapping parts, each
with its own character range, exactly as a long Markdown section is. The
characters are counted from 1 in the canonical text: the whole text of an
HTML page or a Word document, and the text of the chapter of an EPUB. A
page whose passage sits before its first heading, or that has no heading, is
cited as `document, characters 1-60`.

- **Plain text** must be UTF-8. It keeps its lines, and nothing in it is
  read as Markdown: a line that starts with `#` is a line.
- **HTML** is decoded by its byte order mark, or by the character set it
  declares in a `meta` element of its head or in an XML declaration. A
  declared character set that is not known makes the file `unreadable`,
  with the name in the reason. With no declaration, a file that is valid
  UTF-8 is UTF-8, wherever in the file the first other character is, and
  any other file is read as windows-1252. Scripts, styles, the head,
  navigation, forms and their controls, frames, embedded objects, `svg` and
  `math`, templates, dialogs, and elements with `hidden`, `aria-hidden`, or
  an inline `display:none` or `visibility:hidden` hold no text of the page
  and are left out, by the rules `idxr web` uses. A hidden `b`, `i`, `a`, or
  other formatting element that the page never closes, or closes out of
  order, hides the rest of the page, which is at least what a browser
  hides. What is left is the text
  a reader sees: paragraphs and other blocks separated by an empty line,
  list items and table rows on lines of their own, table cells separated by
  ` | `, and preformatted text as it is. The headings `h1` to `h6` give
  each passage its heading path, as in `Guide / Install`. They come from
  the elements and never from the text: a paragraph that begins with `#`,
  `---`, a code fence, or a list marker is body text of its heading. A page
  that is not well formed is read the way a browser reads it. Nothing is
  run and nothing is fetched: a script, a link, an image, and a frame are
  not followed.
- **DOCX** is read from `word/document.xml` in the archive. Every paragraph
  of the body is one paragraph, those of table cells and content controls
  among them, in the order of the document, and its number is what a
  citation names. A paragraph without text keeps its number and makes no
  passage. Only the text of runs is read; a tab or a line break inside a
  paragraph is one space. Drawings, text boxes, text a tracked change
  deleted or moved away, and field instructions are left out; headers,
  footers, footnotes, endnotes, and comments are other parts of the archive
  and are never opened. An archive without that part, that is not a ZIP
  archive, or whose XML cannot be read is `unreadable`, and the reason says
  which.
- **EPUB** is read from the first package its `META-INF/container.xml`
  names. The chapters are the items of the package's spine that are XHTML
  or HTML, are not marked `linear="no"`, and are not the navigation
  document, in spine order; they are numbered from 1, and a chapter without
  text, such as a cover, keeps its number. Each chapter is decoded and read
  by the rules of HTML above. A chapter's path is resolved inside the
  archive, with its `%` escapes decoded first: one that names a place
  outside the archive, or an entry the archive does not hold, makes the
  book `unreadable`, and so do a missing container or package, an item the
  manifest does not hold, and a spine with no chapter. A book whose
  `META-INF/encryption.xml` lists anything but obfuscated fonts is
  encrypted and `unreadable`, and so is one that lists a chapter as an
  obfuscated font; one that only obfuscates its fonts is read.
- **Nothing is unpacked or written.** An archive is read in memory, part by
  part, and no file is created in the folder or anywhere else.

A file that cannot be used is listed in the indexing summary with its
status and one line of reason, and the run goes on: `unreadable` for a file
that is not what its extension says or is damaged, `too large` for one past
a limit, and `no text` for one with fewer letters than the minimum. An
`unreadable` file is read again by the next run.

The limits are fixed:

| Limit | Value |
| --- | --- |
| a text or HTML file | 16 MiB |
| an HTML file after decoding | 64 MiB and 1 KiB |
| a DOCX file | 64 MiB |
| an EPUB file | 128 MiB |
| the canonical text of one file | 32 MiB |
| the entries of a DOCX or EPUB archive | 10,000 |
| the directory of the archive | 8 MiB |
| the XML and HTML parts read from one archive, uncompressed, together | 32 MiB |
| the nodes of one HTML page or EPUB chapter, and their nesting | 200,000, and 1,000 deep |
| the attributes of one HTML page or EPUB chapter, and of one element | 400,000, and 10,000 |
| the paragraphs of a DOCX | 100,000 |
| the chapters of an EPUB | 2,000 |
| one tag or run of text in an XML part, and the nesting of the part | 1 MiB, and 256 deep |
| the namespaces declared by the open elements of an XML part, and one name in it | 1,024, and 256 bytes |

The archive limits are checked from the bytes of the file before the
archive is opened, and the HTML limits before a page is parsed, so a file
built to expand is refused before the memory exists. The nodes of a page are
counted from its tags and its text: a tag, a run of text, and a comment are
one each, and a page of more than 200,000 is `too large` whatever tree it
would parse to. A page within that count whose tree is still larger, as one
of many small tables is, is refused when the tree is measured, at no more
than three nodes for each one counted. A page nested deeper than the HTML
parser accepts, 512 elements, is `unreadable`.

**In the chat**, the citation rail shows the locator beside the path. A
locator that names a long heading is shortened in the heading, so the
number, the path, and the character range stay on screen. The source view
shows the canonical text, extracted again from the file: the lines of a
text file with their numbers, the text of an HTML page, the paragraphs of a
Word document with their paragraph numbers, or the one chapter of an EPUB.
The cited passage is marked, and the title names the locator; the heading
of an HTML page is in it once. A file that changed since it was indexed is
shown as any stale citation is: the passage as it was indexed, with the
current text on `c`.

**A stored conversation** keeps the kind and the place of a source, and
neither its character range nor its text. Its locator is therefore the
heading, `paragraph 4`, or `chapter 3` alone. Opened from the history, the
file is read again and shown at that heading, paragraph, or chapter, with a
notice that the place may have moved; a heading that is no longer in the
page opens the page at its top and says so.

## Scanned PDFs and OCR

A page of a PDF that holds fewer than `min_page_chars` non-space characters
(40 by default) after `pdftotext` is a scanned page, or one that is only an
image. When `tesseract` and `pdftoppm` are both installed, `idxr index`
renders that page alone and recognizes its text, and the page is then
searched and cited like any other: the citation names the PDF and the page
number, and the character range is within the recognized text. A page that
already has enough text is never sent to OCR. OCR runs whenever both
programs are on `PATH`; its one setting is the language.

The language is English (`eng`) unless `ocr.language` names another; see
[The OCR language](#the-ocr-language). The other choices are fixed: 300 DPI,
one block of text per page (`--psm 6`), and a confidence threshold of 60. A page is used when the mean
confidence of its recognized words is at least 60 and it yields at least
`min_page_chars` non-space characters. Any other page, and a page whose OCR
fails or takes more than a minute, produces no passage and is never cited;
the file's reason in the indexing summary names it, with at most eight pages
listed:

```text
idxr: report.pdf: 3 of 12 pages have no usable text (page 2: OCR confidence 41 is below 60; page 7: pdftoppm and tesseract did not finish within 1m0s; page 9: OCR found too little text)
```

The other pages of that PDF are indexed. A PDF none of whose pages is
usable keeps the `no_text` status, with a reason that begins `no text
layer:`. Recognized text is never quoted in a reason.

While pages are recognized, the commands write progress such as
`idxr: OCRed 3 of 12 pages of report.pdf` (not with `--quiet`), and the
indexing screen counts the pages of the PDF it is reading. OCR is slow: a
large scanned PDF can make a run many times longer than a text PDF.
Interrupting it is safe: the PDF being read is left as it was, and the
previous index still answers.

Recognized pages are cached in the index, by the content of the PDF and the
page number, with the OCR engine that read them, its language included: a
PDF read again with the same content and the same language, also under
another name, is not recognized again. A refused
page is cached too, so its reason comes back without OCR running again; a
page whose OCR failed is not, and the PDF is read again on the next run.
The cache holds about as much text as the recognized pages, beside their
passages, and the rows of a PDF that is no longer in the folder are removed
by the next run. The text one PDF holds, from its text layer and OCR
together, is bounded at 64 MiB; pages past it are named with `OCR text limit
reached`. Opening a citation, a stored conversation's citation, or a PDF from
the contents screen shows the cached page text when the file is unchanged,
and starts no OCR.

Without the OCR programs, a scanned page stays without text, and the reason
names the missing program, such as `no text layer: the pages hold no
extractable text, and OCR is unavailable: tesseract is not installed`. Such
a PDF is read again, unedited, by the first run that has both programs, and
so is a PDF an earlier build left without text. `idxr doctor` reports the
two programs in its `ocr` check.

### The OCR language

`tesseract` recognizes a page with the language it is told, and reads a
language it was not told poorly. The language is the setting `ocr.language`;
without it, it is English (`eng`). To read Indonesian scans that also hold
English:

```text
idxr config set --ocr-language ind+eng
idxr index
```

The value is one to eight tesseract language names joined by `+`, at most 64
bytes in all. A name is 1 to 32 ASCII letters, digits, underscores, dashes,
or slashes; it starts with a letter or a digit, and has no slash at its
start or end and no two in a row, so the script packs are names too, as in
`script/Latin+eng`. Any other value is refused, and the message names
`ocr.language` and the flag or variable that gave it. More languages make
OCR slower and can lower a page's confidence, so name the ones the scans
hold.

The language is set in three ways, like most settings: `"ocr": {"language":
"ind+eng"}` in the configuration file, `IDXR_OCR_LANGUAGE` for a run, or
`idxr config set --ocr-language`, which writes it to the file. An empty
`--ocr-language ""` removes the setting from the file, and the language is
`eng` again. `idxr config` shows the language in use on its `ocr` line, and
`idxr config set` with other flags keeps it. A workspace can name a language
of its own, `"ocr": {"language": "ind+eng"}` in its entry of `workspaces`,
which is used for that workspace's folder in place of this one; see
[Workspace settings](#workspace-settings). The terminal chat uses the
language in the file. `IDXR_OCR_LANGUAGE` given to one run changes the
language for that run and back for the next, and each is a change of
language as described below; set it in the file unless every run has the
variable.

Each language needs its tesseract language pack, which is installed apart
from idxr: on Debian and Ubuntu `sudo apt install tesseract-ocr-ind` for
Indonesian, and likewise for other languages; on macOS with Homebrew `brew
install tesseract-lang`. `tesseract --list-langs` lists what is installed.
`idxr doctor` checks the two OCR programs and not the packs. A language
whose pack is missing makes every OCR page fail, also when the packs of the
other languages named with it are installed, and the indexing summary names
each page and the language:

```text
idxr: report.pdf: 1 of 12 pages have no usable text (page 2: tesseract failed: the data of the language ind is not installed)
```

Those pages have no passage until the pack is installed. Until then every
run, of `index` and of an `ask` that brings the index up to date, reads
those PDFs again and tries their pages again, and with meaning-based search
embeds the passages of their text pages again; install the pack, or set the
language back, before indexing a large folder of scans.

The language is part of the OCR engine recorded with each cached page, so a
page recognized in one language is never reused for another. After the
language changes, the next `idxr index` that has both OCR programs reads
again, unedited, every PDF whose pages were recognized, and no other file: a
PDF with a text layer on every page, a Markdown file, and any other
unchanged file are skipped as usual. In a PDF that is read again, only the
pages without a text layer are recognized again, in the new language; the
PDF's passages are all written again, those of its text pages included, and
with meaning-based search they are all embedded again. With an API endpoint
for embeddings those passages are sent again, and the egress log records
it. The cached pages of the other language are removed as each PDF is
written, also for a page the new language could not read, so once a PDF is
written again a source view no longer shows its pages in the old language;
until then it shows the pages as they were last recognized. Changing back
recognizes the pages again. A run that is interrupted leaves the index
usable, with the PDFs it finished in the new language; the next run reads
the PDFs again, whatever its language, also the one from before the change,
and recognizes only the pages that are not cached in its language. A run
without the OCR programs reads nothing again for the language, and the
first run that has them does.

## Checking the machine

When a run goes wrong, `doctor` shows in one place what the machine has and
what it lacks, instead of one error at a time:

```sh
./idxr doctor
```

```text
ok    runtime          idxr 1.2.0, go1.26.11, linux/amd64
ok    configuration    /home/you/.config/idxr/config.json
ok    workspaces       2 workspaces, default is active
ok    folder           workspace default: /home/you/notes, 6 supported files
warn  pdftotext        not installed; PDF files will be reported as unreadable, and Markdown files are still indexed
      hint             install poppler (the package is often named poppler-utils)
warn  ocr              pdftoppm is not installed; scanned PDF pages are not OCRed, and text PDF pages are still indexed
      hint             install poppler (the package is often named poppler-utils)
ok    index            /home/you/.cache/idxr/3f0c9a1d5b7e2468ace013579bdf2468/index.sqlite, 4 files, 12 passages, english tokenizer
ok    disk             8.2 GiB free
ok    local service    http://localhost:11434, 2 models
fail  chat model       llama3.2 is not offered by the local service
      hint             ollama pull llama3.2
skip  embedding model  keyword search is configured
ok    egress log       no request has been recorded; there is no log at /home/you/.local/state/idxr/egress.log
8 ok, 2 warn, 1 fail, 1 skip
```

Each check has one status. `ok` is fine, `warn` is something that still
works with less, `fail` is something a run would stop on, and `skip` is a
check that does not apply. A check that needs an action has a hint on the
line below it. The last line counts the statuses.

| Check | Failure | Warning |
|---|---|---|
| runtime | | |
| configuration | missing, or not valid | |
| workspaces | | |
| workspace | | (status `skip`) one line for each workspace not examined whose folder is missing |
| folder | missing, not a folder, unreadable, or it contains idxr's own cache, configuration, or state directory; the workspace named does not exist; or there is no workspace and no folder | no Markdown, PDF, text, HTML, DOCX, or EPUB file |
| pdftotext | | not installed, or it reports no version |
| ocr | | `tesseract` or `pdftoppm` is not installed (the detail names which, and says scanned PDF pages are not OCRed), or one reports no version |
| index | damaged: it cannot be read, or it fails SQLite's integrity check; or written by a newer build of idxr, which this build refuses and leaves as it is; or it records a keyword tokenizer this build does not know, which the next `idxr index` repairs | never built; written by an older version, with whether the next run upgrades it in place or rebuilds it, why, and what a rebuild embeds again; or not read because its write-ahead log is pending (another run has it open, or a run was interrupted) |
| disk | less than 1 MiB free for the cache | less than 256 MiB free |
| local service | not reachable, or the chat model is not installed, while it writes the answers | not reachable while it only computes embeddings, or the embedding model is not installed |
| chat model | the configured local model is not installed, the endpoint does not answer, there is no API key, or sending to the endpoint was never confirmed | the endpoint lists no models, or does not list the configured one (it may still work) |
| embedding model | the configured local model is not installed, or the endpoint cannot be used | the endpoint lists no models or not the configured one, the index was embedded with another model, is out of date, or holds no embeddings |
| egress log | | the log exists and cannot be read; the reason is in the detail |

When the chat model check passes, its line ends with the context window the
prompts are sized to and where the number came from:

```text
ok    chat model       llama3.2 (local); context window 131,072 tokens, reported by the local service
```

The source is one of `from the setting chat.context_tokens`, `reported by the
local service`, `from the table of known models`, or `the fallback`, which
means the window is not known and 8192 is used; see
[The token budget](#the-token-budget).

With meaning-based search configured, the embedding model line ends with the
relevance floor a question runs with, the embedding model it belongs to, and
where it came from:

```text
ok    embedding model  nomic-embed-text (local), every passage in the index is embedded with it; relevance floor 0.50 for nomic-embed-text, the model of the index: from the model table
```

The model is `the model of the index` once the folder is indexed, because a
question is scored against the index's vectors, and `the configured model`
before that. The source is one of `from the model table`, `set by
search.min_cosine`, or `the default, because this build does not know the
model`; see [The relevance floor](#the-relevance-floor). When the configured
model is not the one the index was embedded with, the check is a warning
that names both, and it names no floor, because no question runs with one.
The same is true when the index holds no embeddings yet or the model cannot
be checked; the line then says why. The line is part of the check's detail:
the report has the fields it had.

The egress log line shows the last five requests that left the machine,
oldest first; see [The egress log](#the-egress-log):

```text
ok    egress log       the last 2 requests, oldest first, in /home/you/.local/state/idxr/egress.log: 2026-12-11 09:30:15 UTC, workspace default, rerank to https://api.openai.com/v1 with gpt-4o-mini, 20 candidates, about 4,210 tokens; 2026-12-11 09:30:17 UTC, workspace default, chat to https://api.openai.com/v1 with gpt-4o-mini, 6 sources, about 5,873 tokens
```

`doctor` examines the settings the commands run with: the file under the
`IDXR_` variables of [Configuration](#configuration). When a variable is
set, the configuration check names it.

The `workspaces` line counts the workspaces and names the active one, and
the one examined when that is another. The folder check names the workspace
it examined. A missing folder of the examined workspace is a `fail` whose
hint names `idxr workspace list`, `IDXR_WORKSPACE`, and `IDXR_FOLDER`; a
missing folder of another workspace is a `workspace` line with the status
`skip`, so a drive that is away does not fail the report. An empty list
fails the folder check with the setup hint. `--workspace NAME`, or
`IDXR_WORKSPACE`, examines another workspace.

`doctor` runs before the first setup too. With no configuration, that is the
failed check, the checks that need it are skipped, and the rest still run. A
folder given with `--folder` is examined instead of the configured one:

```sh
./idxr doctor --folder ~/notes
```

With `--json` the report is one document on one line, in the form of the
other commands:

```sh
./idxr doctor --json
```

```json
{"version":1,"command":"doctor","ok":false,"checks":[{"name":"runtime","status":"ok","detail":"idxr 1.2.0, go1.26.11, linux/amd64","hint":""},{"name":"chat model","status":"fail","detail":"llama3.2 is not offered by the local service","hint":"ollama pull llama3.2"}],"error":"1 check failed"}
```

`checks` holds every check in report order; the example shows two of the
eleven, or more with a `workspace` line. `ok` is true and `error` is empty exactly when the status is 0.

| Status | Meaning |
|---|---|
| 0 | no check failed; warnings do not change the status |
| 1 | at least one check failed |
| 2 | a usage error: an unknown flag or an argument |
| 130, 143 | interrupted by `SIGINT` or `SIGTERM`; the checks that had finished are still reported |

The report goes to standard output. Standard error is used only when the
command itself fails: a usage error, an interruption, or a report that could
not be written.

`doctor` writes nothing. It does not create, update, repair, or checkpoint
the index, does not write the configuration, and does not touch the folder;
it reads the egress log without a lock, a mode change, or a state directory
created for it;
it opens the index as an immutable file and only when the file exists, so
not even SQLite's companion files are created or written. An index that
another run is writing, or that an interrupted run left with a pending log,
is reported and left alone. The integrity check verifies the structure of
the index, not every byte of its content. There is no repair mode: each hint
names the command to run.

It sends no note text, no question, and no file name anywhere. It asks the
local service for its model list and, for a local chat model with no window
set, for the description of that model; and a remote endpoint for its model
list and nothing else. That one request carries the API key, so `doctor` holds to
the rule of the other commands: an endpoint is contacted only when sending
to it was confirmed in the setup screen for that folder. Otherwise the check
fails, says so, and nothing is sent. When the endpoint lists its models, the
configured chat and embedding names are compared with the list. A name that
is missing is a warning, not a failure, because a gateway may accept a name
it does not list; a list with no names is a warning that the name was not
verified. Each wait on a model service, the keyring, `pdftotext`, `tesseract`,
or `pdftoppm` is given up after three seconds.

With both OCR programs installed, the `ocr` line names them and their
versions:

```text
ok    ocr              /usr/bin/tesseract, version 5.3.0; /usr/bin/pdftoppm, version 24.02.0; scanned PDF pages are OCRed
```

A missing OCR program is a warning, never a failure: the exit status stays
0, and indexing goes on without OCR.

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
  to the endpoint. A passage can be sent as the whole section it sits in, up
  to 2000 characters of the same file. Secret values found in the passages
  are replaced first; see [Secret redaction](#secret-redaction). With `search.rerank` on, the question
  and the first 600 characters of each candidate passage, up to 20 of them,
  are sent to the same endpoint once more, before the answer. That is more
  passages than the answer's prompt holds: the candidates are the passages
  the sources are then chosen from.
- **Remote embeddings:** the text of every indexed file goes to the endpoint,
  and so does each question when it is asked, together with the two
  questions before it in the conversation.

idxr only sends data out under a configuration you confirmed in the setup
screen on this machine. If the configuration file is edited by hand, copied
from another machine, or changed by something else so that it sends data
somewhere new, the next start shows the setup screen again and sends nothing
until you confirm. `idxr index` and `idxr ask` cannot show that screen, so they
stop with status 1 and send nothing. The confirmation is kept per folder: a
run pointed at another folder with `--folder` needs its own. It is decided
on the settings the folder runs with, so a workspace whose own search
settings turn remote embeddings on needs a confirmation for its folder, and
the setup screen names those settings and says that they send the folder's
text before it is confirmed; see [Workspace settings](#workspace-settings). Settings from
the environment and a file written by `idxr config set` are held to the same
rule: neither is a confirmation. `idxr doctor`
follows the same rule: it asks a remote endpoint for its model list only
under a confirmed configuration, and never sends text from the folder.

`idxr mail` connects only to `imap.gmail.com`, over TLS with a verified
certificate, sends it only the address and the app password, and sends no
message anywhere. Mail is indexed like notes, so it leaves the machine only
under the same confirmed configuration as notes would.

`idxr web sync` connects to the sites of the URLs you added, and to a site
one of them redirects to. Each request carries the URL, a user agent that
names idxr and its version, and, for a page it already holds, the `ETag` and
`Last-Modified` values that site sent before. It sends no note, no question,
no cookie, no key, and no address of the page it came from. The site sees
your network address, as it does when you open the page. `web` does not ask
for the confirmation above, because nothing of yours is sent; the pages it
writes are then indexed like notes, and leave the machine only under the
same confirmed configuration as notes would.

`idxr google setup` and `idxr google sync` connect to Google only: the
consent page in your browser, the token endpoint
(`oauth2.googleapis.com`), and the Drive API (`www.googleapis.com`), over
TLS with a verified certificate, through the proxy of the environment when
one is set. The token endpoint is sent the client ID, the client secret, and
the authorization code or the refresh token; Drive is sent an access token,
a user agent that names idxr and its version, and the IDs of the documents,
PDFs, and folders it asks about. It sends no note, no question, and no other
key, and it follows no redirect, so a token goes nowhere else. `google` does
not ask for the confirmation above, because nothing of yours is sent; the
documents and PDFs it writes are then indexed like notes, and leave the machine only
under the same confirmed configuration as notes would.

`idxr db setup` and `idxr db sync` connect to the configured PostgreSQL
server and to nothing else; `idxr db status` connects to nothing. The server
is sent the user, the database name, the password in the form the server
asks for, and fixed catalog queries; with `--samples` it is also sent one
query per table that names the table and its columns. It is sent no note
and no question. Whether the connection is encrypted, and whether the server
is checked, is what `db.sslmode` says; a server that asks for the password
in the clear over a connection that `verify-full` did not check is refused. `db` does
not ask for the confirmation above, because nothing of yours is sent to a
model; the files it writes are then indexed like notes, and leave the
machine only under the same confirmed configuration as notes would. That
includes sampled rows: with a remote model, a question can send rows that
`--samples` copied.

When the index has to be rebuilt, the text is sent again. The run reports
that, with the address, and a rebuild for a new index layout is not started
until you have confirmed again. See [The index over time](#the-index-over-time).

Each request that carries your text is recorded, without the text, in the
egress log; `idxr doctor` shows the last ones. See
[The egress log](#the-egress-log). The confirmation and the log follow
different rules: the confirmation is about the configured address, so an
endpoint at `localhost` or `127.0.0.1` still needs it, while the log skips a
host that is `localhost` or a loopback address, because nothing leaves. A
confirmation can therefore exist without a matching line.

### Secret redaction

A person who confirms a remote chat model has agreed that passages leave the
machine, not that every key inside them is sent as it is. When the chat
backend is the API endpoint and that endpoint is not on this machine, idxr
scans the text and the heading of every passage as it is copied into a
request, and replaces each secret value it finds with `[redacted]`. That
covers the prompt of an answer, including a passage sent as its whole
section, and the request of a re-ranking call.

What the scan finds:

- private-key blocks, from the `BEGIN` line through the `END` line, and the
  part of one that a passage was cut inside;
- JSON Web Tokens;
- AWS access key IDs, GitHub tokens, Slack tokens and webhook addresses,
  Google API keys, Stripe live and restricted keys, and `sk-` API keys;
- the value of an `Authorization` header with the `Bearer` or `Basic`
  scheme, of eight characters or more: the value, not the header or the
  scheme;
- any run of 32 or more ASCII letters, digits, and `+ / = _ -` that holds a
  letter and a digit and carries at least 3.0 bits of entropy per
  character, as a whole or in any 32 characters in a row, so padding joined
  to a value does not hide it. A random 32-character hexadecimal or base64
  value is one;
- in the text of a passage, the piece of a value at its first or last
  character: a file is cut into passages by length, so a passage can begin
  or end inside a key. A run of 8 or more letters, digits, `+ / = _ -`, and
  dots that touches either end, with a letter and a digit in it, is
  replaced. A passage that ends with a full stop, a line break, or a plain
  word has no such piece. Headings are not scanned this way.

A prefixed key is found at the start of a word and after `_` or `-`, as in
`id_AKIA…`.

Where two of these overlap, the text is replaced once, from the start of
the first to the end of whichever reaches furthest, and counted once.

The scan runs before the request is fitted, counted, and recorded. A passage
therefore fits or is left out whole by its redacted text, the prompt cost is
that of the request that was sent, and so are the tokens of its line in
[the egress log](#the-egress-log). A re-ranking request shows the first 600
characters of each passage: the passage is scanned whole first, so a value
that crosses that cut is replaced whole and no part of it is sent, and a
`[redacted]` that starts before the cut is shown whole.

The model is told, in the rules of every prompt, that `[redacted]` stands
for text that was removed and that it must not guess or restore it. The
reader is told too. The chat shows a note on the exchange, and `idxr ask`
writes a warning to standard error and to the `warnings` of its JSON
document, which `--quiet` does not hide:

> Secret text was redacted before sending to the model: 2 values replaced
> with [redacted]. Add a safe pattern to redaction.allow to keep it.

The number is the values replaced in what was sent for the question: a value
in both the re-ranking request and the prompt counts in each, and a passage
that was not sent counts for nothing. The sentence never holds a value, a
file name, or a place. It is written as soon as the passages are chosen, so
it is there whatever the question then ends as: a model failure, an answer
cut off at the size limit, a stopped answer, or no room in the window after
a re-ranking call. A question that replaced nothing says nothing. The
number is never lower than what left: a question stopped in the instant
between its passages being chosen and its prompt being sent still names
that prompt.

Only the copies sent to the model change. The files, the index, the
passages a citation shows and opens, and the citations of `idxr ask` hold
the text as it is, and a stored conversation holds the place of each source
and the answer, never passage text. Asking the same question again replaces
the same values.

`redaction.allow` in the configuration file lists regular expressions for
values that are safe to send, such as the example keys of a vendor's
documentation; a value is kept when a pattern matches the whole of it. See
[Settings only the file holds](#settings-only-the-file-holds).

What the scan does not cover:

- **It finds common shapes, not every secret.** A password in a sentence or
  inside a URL, a short token, or a key in a format it does not know is sent
  as it is. So is the piece of a value that the edge of a passage cut off
  when the piece is under 8 characters or holds only letters or only digits:
  a passage is scanned by itself, not the file it comes from. It
  also replaces text that only looks like a secret. An identifier with a
  letter and a digit that happens to end a passage, such as a file name, is
  replaced like a cut key; so is a long identifier, a file path, or a URL
  made of letters, digits, `/`, `-`, and `_` that runs to 32 characters
  with a digit in it. The note says how many values went, and the allowlist
  keeps the ones you name.
- **The question and the earlier turns of the conversation are sent as
  typed.** So is the name of the file a passage comes from, and its place in
  the file.
- **Remote embeddings are not scanned.** With the API embedding backend the
  text of every indexed file is sent as it is, at indexing time.
- **A local model and an endpoint on this machine are not scanned.** A chat
  model of the local service, and an API endpoint at `localhost` or a
  loopback address, receive the passages as they are and show no note:
  nothing leaves the machine.

### The egress log

The confirmation says that sending is allowed; the egress log says what was
sent. idxr appends one line for each request that carries your text to a
model endpoint:

- a question sent to the API key chat backend (`chat`): the number of
  sources in the prompt and the prompt's estimated tokens;
- a re-ranking call (`rerank`): the number of candidate passages and the
  request's estimated tokens, with the room kept for the reply;
- a batch of texts sent to remote embeddings (`embed`): the number of texts
  and their estimated tokens. Indexing sends batches of up to 32 passages; a
  batch the endpoint rejects as too large is sent again in smaller pieces,
  and each attempted batch is a line. A question embedded for meaning-based
  search is a batch of one text, the retrieval query.

Each line also has the time (UTC, to the second), the workspace the folder
belongs to (empty for a folder that is no workspace: the mail folder, a web
folder, or a `--folder` run outside the workspaces), the endpoint address,
and the model. A `chat` or `rerank` line has the SHA-256 of the question as
it was sent: with its filters taken out, which is not always what you typed.

```json
{"time":"2026-12-11T09:30:17Z","workspace":"default","endpoint":"https://api.openai.com/v1","model":"gpt-4o-mini","kind":"chat","passages":6,"tokens":5873,"question_sha256":"d96a26d428b61fbb1aa61d1c0762dce41ecddd981e92ada2f0bbbe928499cc5d"}
```

What is never written: the question, a passage, a file name, a note, the
answer, or the API key. The hash lets you check whether a question you
remember was sent (`printf %s 'what did we decide on pricing?' | sha256sum` gives the hash of the example above); it does not hide
a question that is short or common, which can be guessed and hashed. The file
is private to you for that reason.

A line is a request, not a delivery: it is written just before the request
is sent, so one that then fails is still there. A connection the client
retries is one line. A question that ends before anything is sent (no
passage found, no room in the context window, an invalid filter) writes
nothing.

Only what carries your text is recorded: the local chat and local
embeddings write nothing, and neither does an API key endpoint whose host is
`localhost` or a loopback address. With the local chat and remote
embeddings, only `embed` lines are written.

The file is `egress.log` in the state directory (see
[Where things are stored](#where-things-are-stored)), mode `0600`, set again
each time it is opened for writing; the directory is created `0700` when it is
missing. One JSON object per line. At 1 MiB it is renamed to `egress.log.1`,
replacing the one before, and a new file starts, so at most about 2 MiB are
kept. A lock file, `egress.lock`, keeps two runs from rotating at once on
Linux, macOS, and the BSDs; where there is no advisory file lock, only the
writes of one process are serialized.

Writing the log never stops the work: when it cannot be written (no state
directory, a read-only or full disk, a file that is not a regular file or, on
Linux, macOS, and the BSDs, has a second hard link, or another run holding the
lock for more than a quarter of a second), the line is dropped
and the answer or the index run goes on. The log is a local record, not a
proof: anything that can write your files can change it, and nothing signs
it. There is no switch to turn it off; delete the files to clear it.

`idxr doctor` shows the last five entries, oldest first, from `egress.log`
and from `egress.log.1` when the current file holds fewer, with the time,
workspace, endpoint, model, kind, and counts, and not the hash. A line that
cannot be read is counted and skipped. A log that exists and cannot be read
is a warning; the check never fails. An absent or empty log means that no
request was recorded, not that none was sent: the log may have been deleted,
or could not be written.

## Keys

In the chat:

| Key | Action |
| --- | --- |
| `enter` | ask the question |
| `alt+enter` or `ctrl+j` | start a new line in the question |
| `up` / `down` | recall an earlier question of this run / go forward again |
| `pgup` / `pgdn` | scroll the transcript; in a few steps with full motion, see [Settings only the file holds](#settings-only-the-file-holds) |
| mouse wheel | scroll the transcript, the source text in the source view, the tree in the contents screen, or the list in the related screen; it never recalls a question and never changes the question field |
| `ctrl+c`, or `esc` in the question field, while an answer is being written | stop; the partial text stays |
| `tab` | move focus to the transcript (and from there into the source view) |
| `ctrl+s` | settings |
| `ctrl+g` | workspaces: choose, add, rename, or remove one; see [Workspaces](#workspaces) |
| `ctrl+l` | history: the stored conversations and the bookmarks; see [Sessions](#sessions) |
| `ctrl+o` | contents: the folders, files, and sections of the index; see [Contents](#contents). An answer that is being written goes on |
| `ctrl+r` | re-index |
| `ctrl+x` | show or hide the event panel: indexing summaries, settings notes, and backend notes |
| `ctrl+c` | quit |

`ctrl+g` is used rather than `ctrl+w`, which deletes a word in the question.

The terminal captures the mouse so the wheel can scroll the page. Hold `shift`
while dragging to select text with the mouse; the copy keys above still work.

The question field and the question you sent are full-width blocks in two
different background colours, so the field and the transcript are told apart.
The transcript, the source view, the contents screen, and the related screen
show a scrollbar on
the right when the text is longer than the window. Click the track to move a
page, or drag the thumb.

The event panel is hidden by default. `ctrl+x` shows it above the question
field; while it is hidden, the hint row says how many events are unread. The
indexing summary, a settings change, and a backend note go there. A session
notice, such as that the conversation is kept or that an answer was not saved,
stays in the transcript.

With the transcript focused (`tab`):

| Key | Action |
| --- | --- |
| `j` / `k` | the next / the previous source of the selected answer |
| `[` / `]` | the answer before / after |
| `enter` | open the selected source |
| `y` | copy the selected citation |
| `w` | export the selected answer |
| `b` | bookmark the selected source; again to remove the bookmark |
| `B` | bookmark the selected answer; again to remove the bookmark |
| `R` | related: the notes of other files nearest to the selected source; see [Related notes](#related-notes). With no source selected it does nothing |
| `esc` | back to the question field |

In the source view of a citation, `R` opens the same screen for the citation
on screen.

In the related screen (`R`):

| Key | Action |
| --- | --- |
| `up` / `down`, or `k` / `j` | move over the related notes |
| `pgup` / `pgdn`, `home` / `end` | move a page, or to the first or last note |
| `enter` | open the selected passage in the source view; `esc` there returns to the list |
| `esc` | back to the citation: the transcript, or the source view the screen was opened from. While the list is being read, `esc` cancels the lookup |

In the history screen (`ctrl+l`):

| Key | Action |
| --- | --- |
| `tab` | switch between Sessions and Bookmarks |
| `up` / `down`, or `k` / `j` | move |
| `enter` | Sessions: resume the conversation. Bookmarks: open the answer in its conversation, or the source in the source view |
| `n` | start a new conversation |
| `d` | Sessions: delete the conversation, after `y`; any other key cancels. Bookmarks: remove the bookmark |
| `x` | export the conversation to a new file and show its path |
| `esc` or `ctrl+l` | back to the chat |

In the contents screen (`ctrl+o`); see [Contents](#contents):

| Key | Action |
| --- | --- |
| `up` / `down`, or `k` / `j` | move over the visible rows |
| `pgup` / `pgdn`, `home` / `end` | move a page, or to the first or last row |
| `right` | unfold the folder or file |
| `left` | fold it; on a folded row, or on a section, go to the row that holds it |
| `enter` | fold or unfold a folder; open a file or a section in the source view |
| `a` | start a question about the folder, file, or section, in the question field |
| `/` | type in the search line |
| `esc` or `ctrl+o` | back to the chat |

While the search line has the keyboard, every letter is text: `enter` keeps
the line and returns to the tree, `esc` clears it and returns to the tree,
`ctrl+u` clears it, and `ctrl+o` still closes the screen.

### The question field

- **It wraps and grows.** A question longer than the row continues on the
  next one, under the text and not under the `> `, which is drawn once. The
  field grows with the text up to six rows and takes those rows from the
  transcript, from its bottom: what is at the top of the transcript stays
  there. Past six rows the field keeps its height and scrolls inside itself.
  On a terminal too short to leave the transcript three rows, the field
  stops growing earlier.
- **Line breaks.** `enter` always sends. `alt+enter` and `ctrl+j` start a new
  line; some terminals send `alt+enter` as `esc` followed by `enter`, and
  `ctrl+j` works in all of them. The question is sent with its breaks, and
  the transcript shows them. A break is whitespace to the search. A
  [filter](#narrowing-a-question) value is one line.
- **Editing.** `left` / `right`, `home` / `end`, and `ctrl+p` / `ctrl+n` for
  the row above and below move the cursor; `ctrl+w` deletes a word and
  `ctrl+u` deletes to the start of the line. Text can be pasted. Selecting
  text inside the field is not offered.
- **Recall.** `up` shows the question asked before, and again the one before
  that; `down` goes forward. The arrows recall wherever the cursor is in the
  field. The text being typed is kept: walking back and then forward past
  the newest question returns it, and so does text you changed after
  recalling it. The last 100 questions of this run are kept, in memory only.
  The recall list is not written to a file, and the next start recalls
  none. A question that was asked is kept in its stored conversation, which
  is another thing: see [Sessions](#sessions).
  A question asked twice in a row is kept once.
- **Size.** A question holds at most 2000 characters, a line break being
  one, on at most 250 rows. Text typed or pasted past either is not taken.
- **What the field holds.** Control characters and characters that change
  the direction of text or cannot be seen are removed from typed and pasted
  text as they arrive, so the question that is sent is the one on screen.
- **While an answer is being written**, the row under the field says so and
  names `ctrl+c`, which stops it from anywhere in the chat. A question can
  be typed meanwhile; `enter` sends it once the answer has ended.

The filter line, the question field, the key hints, and the status line all
start two columns in, and no row is wider than the terminal.

In the source view:

| Key | Action |
| --- | --- |
| `e` | open the file in your editor at the cited line |
| `y` | copy the citation |
| `j` / `k`, `up` / `down`, `pgup` / `pgdn` | scroll |
| `g` / `G` | back to the cited passage / to the end of the file |
| `c`, `r` | for a file that changed: show its current text, re-index |
| `esc` | back to the same citation |

The source view shows the whole file, opened at the section the cited
passage sits in. The title names the file, the section's heading, and the
cited lines, and the passage is marked. When the passage starts too far into
its section to be on screen from the heading, the view opens at the passage
instead; the heading is a few lines up. A PDF opens at the page of the
passage, with the page number in the title and the passage's lines marked.
`up` / `down` and `pgup` / `pgdn` scroll, `g` returns to where the view
opened, and `esc` goes back to the same citation. If the file
changed after it was indexed, the view says so and shows the passage as it was
indexed, without its section; `c` shows the current file text and `r`
re-indexes.

## Copying and exporting

Three keys take a citation or an answer out of the chat. Each says what it
did in one line where the key hints are, and the line stays until the next
key. In the input they are ordinary letters.

**`e` opens the cited file in your editor**, from the source view. The
editor is `$EDITOR`, or `$VISUAL` when that is empty, and it is started as
`editor +LINE FILE` with the first cited line of a Markdown or text file. An
HTML, DOCX, or EPUB file is started as `editor FILE`, at its top: its
citation names a heading, a paragraph, or a chapter, which is not a line of
the file. The chat steps aside while the
editor has the terminal and comes back when it exits; the file is then read
again, so a file you changed is shown as changed. Three things to know:

- The value is split at spaces, so `vim -u NONE` keeps its arguments. It is
  not given to a shell, so quotes are not understood: an editor whose path
  holds a space needs a wrapper script or a link.
- `+LINE` is what vi, vim, nano, emacs, and several others read. An editor
  that wants another form opens the file at its top.
- A PDF page is not opened: it has no lines for a line editor, and the view
  says so. It also says so when neither variable is set, when the editor
  cannot be started or fails, and when the file is gone.

**`y` copies the selected citation**, from the transcript or the source
view, as a reference line and the quoted passage:

```text
`pricing.md`, lines 5-10, Pricing / Decision
> ## Decision
>
> We decided on usage tiers with a floor. Every account pays a minimum of
> twenty dollars a month, and usage above the included volume is billed per
> thousand requests.
```

idxr gives the text to the first clipboard command it finds that accepts it:
`wl-copy`, `xclip`, `xsel`, `pbcopy`, or `clip.exe`. Each gets two seconds.
When none is installed or none works, the citation is written to a new file
`citation-YYYYMMDD-HHMMSS.md` in `citations/` under the state directory, and
the line shows `clipboard unavailable; wrote` and the path. `copied` is shown
only when a clipboard command took the text. The terminal's own clipboard
sequence (OSC 52) is not used: a terminal that ignores it cannot say so, and
the chat would report a copy that did not happen. `clip.exe` reads text in
the console code page, so characters outside ASCII can arrive garbled there.

**`w` exports the selected answer**, from the transcript, to a new file
`answer-YYYYMMDD-HHMMSS.md` in `exports/` under the state directory, and
shows the path. The file is the one `idxr ask --out` writes: the question,
the answer, and the sources the answer lists, under their own numbers:

```text
# what did we decide about pricing

We decided on usage tiers with a floor of twenty dollars a month [1].

---

## Sources cited

- [1] `pricing.md`, lines 5-10, Pricing / Decision
  > ## Decision
  >
  > We decided on usage tiers with a floor. Every account pays a minimum of
  > twenty dollars a month, and usage above the included volume is billed per
  > thousand requests.
```

An answer that cites nothing lists the passages the model was given, as the
chat does. Only a whole answer written by a model is exported: ranked
passages, a question with no result, and an answer that was stopped, cut
off, or broken part way are not, and the line says there is no answer to
export.

Both kinds of file have mode `0600`, and their directories are created with
mode `0700` when they are missing. A file is never replaced: a second one in
the same second gets `-2` before `.md`. A passage in a citation is cut at
1000 runes, with `…` marking the cut. Control characters in a note, a
file name, or an answer are removed or shown as a symbol before the text is
copied or written. In an export, a tag, a comment, or an image outside code
is written as text; see [Security notes](#security-notes).

The reference line names the place in the words of the file's kind:
`` `guide.html`, Guide / Install, characters 128-272 `` for an HTML page,
whose heading is part of the place and is not written a second time,
`` `letter.docx`, paragraph 4, characters 105-146 ``, and
`` `story.epub`, chapter 3, characters 1-65 ``; see
[Document formats](#document-formats).

A citation of a resumed conversation is its reference line alone, copied or
exported: a stored conversation keeps where a source is and not its text, so
there is no passage to quote, and no empty quote is written. See
[Sessions](#sessions).

## Sessions

The chat keeps its conversations. Every exchange that finishes is written to
one file, and a conversation can be resumed after a restart, bookmarked,
exported, or deleted.

**Where.** `sessions.db` in `idxr/` under the user state directory, beside
`citations/` and `exports/`; see
[Where things are stored](#where-things-are-stored). It is a SQLite file of
mode `0600`, in a directory created with mode `0700`; an existing state
directory is used as it is. It is not part of the index: the index is a cache
that can be deleted and rebuilt, and this file is your data. Deleting it
loses the conversations and nothing else.

**What is stored.** For each exchange: the question, the answer text, what
the exchange ended as (an answer, ranked passages, nothing found, no room in
the model's window, a refused filter), the note that says why it is not a
whole answer when it is not, whether the answer is partial, the model and
where it runs, what the prompt cost, the time, and the place of each source
the exchange lists: the path, the kind, the lines or the page, and the
heading. For the conversation: an id, the workspace's name, and its folder.

**What is not.** The text of a passage is never stored: the note is in your
folder and in the index already, and the file would otherwise be a second
copy of your notes. A passage that was retrieved and not listed is not stored
at all. No API key, no mail password, and no other secret is stored; an error
a backend returned is stored with the key removed, as it is shown. A deleted
conversation is overwritten in the file, not only unlinked from it.

**The bounds.** At most 100 conversations are kept for a workspace and 200
exchanges in a conversation. When another is saved, the conversation that was
added to longest ago, or the oldest exchange, is dropped, with its bookmarks.
The bounds are fixed; there is no setting for them, and none to turn saving
off. The file is where the feature is; to keep nothing, delete the
conversations, or the file.

**Which chat saves.** A conversation belongs to a workspace, and a workspace
is its folder: a renamed workspace keeps its conversations. A folder given for
one run (`idxr ~/other`) is not a workspace, so that chat saves nothing and
says so once, and the history screen there lists nothing. The same holds for
a chat whose workspace was removed from the list while it was open. The first time a
run saves an exchange, one line under the answer says where the conversation
is kept and how to delete it.

Every finished exchange is saved, whatever it ended as, and an answer that
was stopped or cut off is saved as partial. A save that fails is a line in
the transcript and does not stop the chat; the same failure is said once. A
file at the store's path that is not a session store, or one written by a
newer version of idxr, is reported and left exactly as it is.

**The history screen.** `ctrl+l` opens it; the keys are in [Keys](#keys). It
has two sections, Sessions and Bookmarks, switched with `tab`. Sessions lists
the workspace's conversations, the one added to last first, each with its
time, its number of exchanges, and its first question; `*` marks the open
one.

- `enter` resumes a conversation: its exchanges fill the transcript, with
  their model, their prompt cost, and their sources, and the next answer is
  added to it. The model is given the last turns of the conversation, as in
  a chat that was never closed. The sources are places: the rail, opening
  the file, and the editor work; the source view shows the file as it is
  now, at the cited lines, and says so, because there is no stored passage
  to compare it with. A cited note that is gone from the folder is named
  under its answer.
- `n` starts a new conversation: the transcript is emptied, and the next
  answer creates the session. The conversation before is kept.
- `d` deletes the selected conversation after `y`; any other key cancels.
  Its exchanges and its bookmarks go, and no exported file and no note does.
  Deleting the open conversation keeps what is on screen; the next answer
  starts a new one, which holds only what is asked from then on.
- `x` writes the conversation to a new file `session-YYYYMMDD-HHMMSS.md` in
  `exports/` under the state directory and shows its path.

**Bookmarks.** In the transcript, `b` bookmarks the selected source and `B`
the selected answer; pressing the key again removes the bookmark. A bookmark
is a pointer to the exchange, and to the source when it is one: it copies
neither the answer nor the source. The Bookmarks section lists them, an
answer with its question and its first line, a source with its place and the
question. `enter` opens an answer in its conversation, at its exchange, and a
source in the source view; `d` removes the bookmark and leaves the exchange.
Only an exchange that is in the store can be bookmarked.

**Without a terminal.**

```text
idxr sessions list [--all] [--json]
idxr sessions show ID [--json]
idxr sessions export ID --out FILE [--force] [--json]
idxr sessions delete ID [--json]
```

`list` prints the active workspace's conversations, the one added to last
first: the id, the time, the number of exchanges, and the first question.
`--workspace NAME`, or `IDXR_WORKSPACE`, selects another workspace. `show`
prints one conversation: each exchange with its question, its answer or the
sentence for what it ended as, and its sources; a partial answer is marked.
`delete` removes one, with its bookmarks and nothing else, and does not ask:
the id is explicit. `show`, `export`, and `delete` find an id in any
workspace. `--folder` and `IDXR_FOLDER` are a usage error, because a folder
given for one run has no conversations. The list and the conversation go to
standard output and everything else to standard error. With no store yet,
`list` prints nothing and exits 0. The status is 0, 1 when the id is unknown,
the store cannot be read, or the file cannot be written, and 2 for a usage
error.

An id is `YYYYMMDDTHHMMSS-xxxxxx`: the UTC second the conversation was
created and six random hexadecimal digits, so the ids sort by time.

**A removed workspace.** `idxr workspace remove` takes a workspace off the
list and deletes nothing, so its conversations stay in the store with no
workspace to list them under. `idxr sessions list --all` shows every
conversation in the store, with the name each was stored under, and marks the
ones whose folder no workspace names; they are shown, exported, and deleted
by id like any other.

**The JSON form.** With `--json` each action writes one document with
`version`, `command` (`sessions`), `action`, and `error`, which is empty
exactly when the status is 0. `list` adds `sessions`, a list of records with
`id`, `workspace`, `folder`, `orphaned`, `title`, `created`, `updated`, and
`exchanges`. `show` adds `session`, one such record, and `exchanges`: each
has `number`, `question`, `answer`, `body` (`prose`, `passages`, `nothing`,
`no_room`, or `refused`), `note`, `model`, `origin`, `partial`, `at`, the
prompt cost keys of the `ask` document, and `citations`, each with `number`,
`path`, `kind`, `locator`, `first_line`, `last_line`, `page`, and `heading`,
and no `text`. `export` adds `file` and `session`, the id; `delete` adds
`session`, the id. The times are RFC 3339, in UTC.

**Exporting a conversation.** `sessions export` and `x` write one Markdown
file: a title with the workspace and the time, then each whole answer in the
form of a [saved answer](#copying-and-exporting), and a last line that names
the exchanges left out because they are partial or are not a written answer:

```text
# Conversation in default, 2026-12-09 17:15

# what did we decide about pricing

We decided on usage tiers with a floor of twenty dollars a month [1].

---

## Sources cited

- [1] `pricing.md`, lines 5-10, Pricing / Decision

---

Left out of 2: exchange 2 (partial). Only a whole answer written by a model is exported.
```

A source is its reference line, with no quote. Each exchange is written and
checked as a saved answer on its own, so what holds for one holds for each;
see [Security notes](#security-notes). The file is written by the writer of
every export: mode `0600`, never inside the folder the conversation is
about or the folder of any workspace, and never over a file that exists
unless `--force` is given.

**Continuing from a script.** `idxr ask --session ID "and the next step?"`
continues a conversation of the workspace the run uses. The model is given
the conversation's last turns as the chat would give them, the last stored
question is used for the search when the new one names no subject, and the
finished exchange is added to the conversation, whatever it ended as; an
interrupted answer is added as partial. An id of another workspace is
refused with the name of the workspace it belongs to, and `--folder` or
`IDXR_FOLDER` with `--session` is a usage error; both are refused before the
index is updated or the model is asked. When the answer was written and the
exchange could not be saved, the answer is still printed, the cause is
reported, and the status is 1, as for `--out`. Without `--session`, `ask`
reads and writes no session.

## Where things are stored

| What | Where |
| --- | --- |
| Configuration | `config.json` in `idxr/` under the user configuration directory (`~/.config/idxr/` on Linux), mode `0600`, with a `version` |
| Index | one directory per indexed folder in `idxr/` under the user cache directory (`~/.cache/idxr/` on Linux), mode `0700` |
| API key | the operating system keyring |
| Mail app password | the operating system keyring, account `mail:<address>` |
| Mail | the mail folder, `idxr/mail/<address>` under the user data directory by default, mode `0700`, files `0600` |
| Copied citations and exported answers | `citations/` and `exports/` in `idxr/` under the user state directory: `$XDG_STATE_HOME` when it is set and absolute, else `~/.local/state` on Linux, `~/Library/Application Support` on macOS, and the user configuration directory on Windows; mode `0700`, files `0600` |
| Conversations and bookmarks | `sessions.db` in `idxr/` under the user state directory, mode `0600`; see [Sessions](#sessions) |
| The token of the local API | `api.token` in `idxr/` under the user state directory, or the file `serve --token-file` names, mode `0600`; see [The local API and the MCP server](#the-local-api-and-the-mcp-server) |
| The time of the last completed index run | `last-indexed` beside the index, in its directory in the cache, mode `0600` |
| The record of requests that left the machine | `egress.log` and `egress.log.1` in `idxr/` under the user state directory, mode `0600`, with `egress.lock` beside them where the system has an advisory file lock; see [The egress log](#the-egress-log) |
| An exported conversation | `session-YYYYMMDD-HHMMSS.md` in `exports/` under the state directory, or the file you name with `sessions export --out`, mode `0600` |
| An answer saved with `ask --out` | the file you name, outside the indexed folder, mode `0600` |
| Web pages | `Web` inside the workspace's folder, made mode `0700`, one Markdown file per page, mode `0600`; see [Web pages](#web-pages) |
| The list of added URLs and the record of the pages | `.idxr-web.db` in that `Web` folder, mode `0600`, with a version; beside it `.idxr-web.lock`, and `.idxr-web.db.damaged-<time>` when a state that could not be read was moved aside |
| Google Docs | `Google Docs` inside the workspace's folder, made mode `0700`, one Markdown file per document, mode `0600`; see [Google Docs](#google-docs) |
| The record of the copied documents | `.idxr-google.db` in that `Google Docs` folder, mode `0600`, with a version; beside it `.idxr-google.lock`, and `.idxr-google.db.damaged-<time>` when a state that could not be read was moved aside |
| Drive PDFs | `Drive PDFs` inside the workspace's folder, made mode `0700`, one PDF file per owned Drive PDF, as Drive holds it, mode `0600`; see [Drive PDFs](#drive-pdfs) |
| The record of the copied PDFs | `.idxr-drive-pdfs.db` in that `Drive PDFs` folder, mode `0600`, with a version; beside it `.idxr-drive-pdfs.lock`, and `.idxr-drive-pdfs.db.damaged-<time>` when a state that could not be read was moved aside |
| Google client secret and refresh token | the operating system keyring, accounts `google-client-secret:<address>` and `google-refresh-token:<address>` |
| Google client ID and account | `google.client_id` and `google.account` in the configuration file |
| The description of a PostgreSQL schema | `Database` inside the workspace's folder, or the folder `db.folder` names, made mode `0700`, one Markdown file per object in `<schema>/tables`, `views`, `functions`, `types`, and `extensions`, mode `0600`; see [PostgreSQL](#postgresql) |
| The record of the copied objects | `.idxr-db.db` in that folder, mode `0600`, with a version; beside it `.idxr-db.lock`, and `.idxr-db.db.damaged-<time>` when a state that could not be read was moved aside |
| Database password | the operating system keyring, account `db:<user>@<host>:<port>/<database>`, or `IDXR_DB_PASSWORD` |
| Database connection | `db.host`, `db.port`, `db.database`, `db.user`, `db.sslmode`, and `db.folder` in the configuration file |

Nothing is written anywhere else. The `Web` folder, the `Google Docs`
folder, the `Drive PDFs` folder, and the `Database` folder are the four
places idxr writes inside a folder it indexes, and there
it writes only the files it made and those hidden files. The index holds a copy of the text of your
notes, the mail folder a copy of your mail, and the session store your
questions and the answers to them, which is why each is private to your user.
To start over, delete the cache directory and the configuration file; to
reclaim the space of one index, use `idxr cache remove`, see
[The index cache](#the-index-cache). The
conversations are deleted with `idxr sessions delete`, or all at once by
deleting `sessions.db`. A folder that contains idxr's own cache,
configuration, or state directory (your whole home directory, for example) is
refused, because idxr keeps its cache, configuration, and state outside the
folder it indexes; move the directory with `XDG_CACHE_HOME`,
`XDG_CONFIG_HOME`, or `XDG_STATE_HOME` to index such a folder.

## The index cache

The cache holds one directory per indexed folder in `idxr/` under the user
cache directory (`~/.cache/idxr/` on Linux; `XDG_CACHE_HOME` moves it). The
directory is named by the folder's id, 32 lowercase hex characters made from
the folder path, so the folder name does not appear in the cache. It holds
`index.sqlite`, its write-ahead log and shared-memory files, and the
`open.lock` and `write.lock` files. Three commands show it and reclaim one
index:

```text
idxr cache list [--json]
idxr cache size [--json]
idxr cache remove FOLDER|ID [--json]
```

```sh
./idxr cache list
```

```text
3f0c9a1d5b7e2468ace013579bdf2468   197.3 MiB  2026-12-10 14:02  -     /home/you/notes
9b1e0d4c7a2f5e8136b0c9d2e4f6a8b1     2.1 MiB  2026-11-02 09:40  held  /home/you/work
d41d8cd98f00b204e9800998ecf8427e      4.0 KiB  2026-10-01 08:15  -     (unknown)
```

`list` prints one line per entry, largest first: the id, the size, the time
of its last change, `held` when a run is opening or writing that index, and the
folder it was built from. Every directory with a 32-hex name is an entry,
whatever it holds; a stray file or another name is not. The folder is read
from the index whatever version of the layout it records, and is `(unknown)`
for a damaged index, an empty directory, or an index that never recorded a
folder: such an entry is removed by its id. The size counts every file of the
entry, the write-ahead log too; a link counts as its own length and is not
followed, and a hard link counts once per name, so the size is an upper bound
on what a removal frees. The last change is the newest time of the index
files, without the lock files, the shared-memory file, and an empty
write-ahead log: a question that only reads does not move it. A `list` or
`size` writes nothing, unless an index has a non-empty write-ahead log
pending, when reading its folder may update the shared-memory file next to it.

`size` prints the total and the number of entries:

```text
199.4 MiB (209087283 bytes) in 3 entries
```

`remove` removes one entry and nothing else: not the folder, not its notes,
not the configuration, and not another entry. Give the folder the index was
built for, or the id `list` shows. A folder that is gone is given by the path
`list` shows; an existing folder is always taken as a folder, even when its
name looks like an id. The next `idxr index` or `ask` for that folder builds
the index again.

```sh
./idxr cache remove ~/old-project
```

```text
Removed 3f0c9a1d5b7e2468ace013579bdf2468, 197.3 MiB, the index of /home/you/old-project. The folder and the configuration are unchanged.
```

`remove` refuses, with status 1 and nothing changed:

- an entry a run holds: an `index`, an `ask` that updates the index, or a
  chat that is opening or updating it. Try again when it ends;
- an index that records another folder than the one given, as a cache copied
  from another machine can hold;
- an id with no entry, a folder with no index, and an entry that is a file or
  a link;
- a cache directory that is missing or cannot be written.

The locks are the only record of a run the command can see. A terminal chat
that has an index open and is idle holds no lock, so that index is removed
under it: on Linux and macOS the chat keeps answering from the removed files
until it is closed, and its next update fails and says so; on Windows the
removal fails. On a system without advisory file locks, no entry is reported
held, and a removal of an entry in use fails at the rename. Close the chat
first.

The command needs no configuration and reads none, takes no `--workspace` or
`--folder`, ignores `IDXR_WORKSPACE` and `IDXR_FOLDER`, and opens no model
and no index for a search. The list, the total, and the removal go to
standard output, and problems to standard error. A missing cache directory is
an empty cache for `list` and `size`, and a failure for `remove`. To start
over completely, delete the whole cache directory and the configuration file;
`remove` takes one index only.

With `--json` each command writes one document with `version`, `command`
(`cache`), `action` (`list`, `size`, or `remove`), `ok`, `caches`, and
`error`. `caches` holds one object per entry: `id`, `folder` (empty when
unknown), `size` in bytes, `last_change` in RFC 3339, UTC (empty when unknown),
and `held`. For `list` and `size` it holds every entry; for `remove`, the one
removed. `size` adds `total` and `count`, and `remove` adds `removed`, the id,
which is empty when nothing was removed. A usage error with `--json` still
writes a document, with `ok` false.

| Status | Meaning of `idxr cache` |
|---|---|
| 0 | done |
| 1 | the entry is held, absent, not a directory, or records another folder; or the cache directory cannot be used |
| 2 | a usage error: no or an unknown subcommand, an extra or missing argument, or a flag other than `--json` |

## The index over time

The index is a cache of your notes. It records the version of its own layout,
and a build of idxr that uses a later layout does one of three things with an
index it finds:

- **Upgrade it in place.** When the change only adds to the layout, the index
  is carried forward in one transaction. Its files, passages, and embeddings
  stay as they are, nothing is read or embedded again, and a remote
  configuration stays confirmed. If a step fails, the index is left exactly as
  it was and the run stops with a message that names the version; nothing is
  rebuilt. The layout that records sections (version 4) is such a change: an
  index from an earlier build gets its sections from the passages it already
  holds, by starting a new section wherever the heading path or the page
  changes. The layout that caches OCR pages (version 5) is another: an index
  from an earlier build gets an empty OCR cache, and each PDF it holds is
  marked as indexed before OCR existed, so a scanned PDF left without text
  is read again by the first run that has the OCR tools, and no other file
  is read or embedded again. The layout that stores a sketch of each file
  (version 6) is a third: an index from an earlier build gets the sketches
  from the passages it already holds, so copies of one document are
  recognized at once, and no file is read or embedded again. A build from
  before version 6 refuses an index this build has upgraded; run it with the
  index removed to build its own.
- **Rebuild it.** When the change cannot keep the stored passages, the index
  is discarded and every file is read again. A change of the chunk settings
  in the configuration file does the same. (A change of the keyword
  tokenizer does not: it rebuilds only the keyword index, from the stored
  passages; see [The keyword tokenizer](#the-keyword-tokenizer).) The run
  says so: the reason, how
  many passages were embedded again, and with which model and backend. For a
  remote backend it names the address, because that is where the text of the
  notes went:

  ```text
  idxr: The index was rebuilt because the chunk settings changed. 12 passages were embedded with text-embedding-3-small (remote api.example.com, at https://api.example.com/v1).
  ```

  The chat shows the same sentence as a note. In `idxr index` it is a
  warning: `--quiet` does not hide it, and the JSON document carries it in
  `warning` and the reason in `rebuilt`.
- **Refuse it.** An index written by a newer build is never upgraded,
  rebuilt, or deleted by an older one. The run stops with status 1 and names
  both versions. Use the newer build, or remove the index file to rebuild it
  with this one.

A rebuild for a new layout also discards the record that a remote
configuration was confirmed for the folder, because that record is kept in
the index. So with a remote configuration such a rebuild waits for you:
`idxr index` and `idxr ask` stop with status 1, send nothing, and leave the
old index where it is until you confirm again in the setup screen. The run
that then embeds again names the rebuild and its reason. That holds however
the rebuild went: if a run is interrupted, or the embedding backend fails,
the next run that embeds still says that it does so because the index was
rebuilt.

`idxr doctor` reads an older index without changing it and says which of
these the next run does. `idxr ask --no-index` never upgrades or rebuilds:
on an index of another version it stops and writes nothing.

After a rebuild, or a run that read or removed at least 100 files, the index
is tidied: its full-text index is merged, the query statistics are refreshed,
and the file is compacted when more than a tenth of it is free space. The
result reports the sizes, on standard error in `idxr index` and as a note in
the chat:

```text
idxr: index 12.3 MiB, vectors 2.1 MiB
```

The sizes are a result, so `--quiet` does not hide them, as it does not hide
the rebuild warning. A smaller run is not tidied and prints no sizes; the JSON
document carries them for every run. If tidying fails, for example because the
disk is full, the run still succeeds with a warning: the index is complete
without it.

## Meaning-based search in a large folder

Meaning-based search compares the question with the embedding of every
passage. How it does that depends on how many passages are embedded, and is
chosen for you; there is no setting.

| Embedded passages | Vector index | How a question is answered |
| --- | --- | --- |
| up to 50,000 | `memory` | Every embedding is loaded into memory once and scanned. Exact. About 39 MB at 50,000 passages of 768 dimensions. |
| up to 100,000 | `exact` | Every embedding is read from the index file in pages of 1,024 and scanned. Exact: the same passages, scores, and order as the scan in memory. The memory is a few pages, whatever the folder holds. |
| more | `ivf` | An approximate index. Only the passages most likely to be near the question are read. Falls back to `exact` whenever the approximate index is missing or out of date. |

A question with [filters](#narrowing-a-question) is the exception: whatever
the folder holds, the embeddings of the passages it matches are read from the
index file and scored exactly, and none of the three is used.

**The approximate index** is an inverted file. An indexing run that leaves
more than 100,000 embedded passages groups them into lists around k-means
centroids: the number of lists is the square root of the number of passages,
between 64 and 4,096; the centroids come from ten iterations over a random
sample of at most 50,000 passages. A question is compared with the centroids,
the 16 nearest lists are read, and the passages in them are scored exactly. So
every score is the true cosine, and the relevance floor applies as before;
what is approximate is that a near passage in a list that was not read is
missed.

- **Recall.** On a synthetic corpus of 20,000 passages of 64 dimensions, the
  ten nearest passages found through 16 lists are, on average, at least 90
  percent of the ten an exact scan finds. A test fails below that floor. It is
  a floor on that corpus, not a promise about yours.
- **The build** runs at the end of `idxr index`, after embedding, and shows
  its progress. It reads every embedding twice and is slow: about a minute and
  a half at 100,000 passages and 20 minutes at a million on a two-core laptop.
  It is paid once, and again when the index no longer covers the folder: a
  fifth of new passages, a change of model, backend, or chunk settings, a
  build that did not finish, or a missing or damaged index. It can be
  interrupted: a partly built index is never used, and the next run starts it
  again. If the build fails, the run still succeeds with a warning and
  questions use the exact scan.
- **Keeping it fresh.** A later run adds the passages it embedded to their
  nearest lists. Once the passages added since the build pass 20 percent of
  the folder, the index is built again. Changing the embedding model, the
  backend, or the chunk settings discards the embeddings and the approximate
  index with them. An index that does not cover exactly the embeddings that
  are stored is not used: a question then scans every embedding from disk,
  which is slower and exact.
- **No build outside indexing.** `idxr ask --no-index` and the doctor never
  build or repair it.

`idxr index` names the vector index on standard error when a run changed it,
and the document carries it for every run:

```text
idxr: vector index: approximate index of 1000 lists, built in 20m11.992s, about 15.5 MiB of memory a question
```

The chat shows a note once, when a run builds the approximate index; the
status line keeps saying "keyword + meaning". `idxr doctor` adds the vector
index to the index check:

```text
ok    index            /home/you/.cache/idxr/3f0c…/index.sqlite, 9120 files, 1000000 passages, english tokenizer; vector index: approximate (ivf), 1000 lists, 16 probes, about 15.5 MiB of memory a question, built 3 hours ago in 20m12s
```

Measured on a laptop with two cores (Intel i7-6600U) that was busy with other
work, with synthetic embeddings of 768 dimensions. Times are the median for
one question; read them as upper bounds for that machine. How to repeat them
is in the design of the `vector-search-at-scale` change.

| | 100,000 vectors | 1,000,000 vectors |
| --- | --- | --- |
| Vectors on disk | 73 MB | 732 MB |
| `memory`: load once, then one question | 1.5 s, then 94 ms; 84 MB held | not used |
| `exact`: one question, one reader | 1.33 s | 15.6 s |
| `exact`: one question, four readers | 0.98 s; 6 MB | 11.9 s; 7 MB |
| `ivf`: build | 1 min 21 s, 317 lists | 20 min 12 s, 1,000 lists |
| `ivf`: one question, 8 lists read | 21 ms | 262 ms |
| `ivf`: one question, 16 lists read | 33 ms; 3 MB | 380 ms; 2 MB |
| `ivf`: one question, 32 lists read | 57 ms | 601 ms |
| Counting the vectors | 5 ms | 12 ms |

An index written before the approximate index existed is upgraded in place
the first time it is opened for writing: two empty tables and one small index
are added, and nothing is read or embedded again.

## Limits

- **A web page is a copy of static HTML, read by a small reader.** No
  JavaScript runs, so a page that builds its text in the browser is reported
  as empty. There is no login, cookie, or paywall handling, and no PDF,
  image, or video download. The reader is deterministic and simple: on a
  page with no `article` or `main` it can keep a sidebar or drop a short
  section. The source URL is in every file; check the page when it matters.
- **A web sync is one level deep, on one host, and capped.** Links are taken
  from the main text of an added page only, 50 per added URL and 200 pages
  per run, in order. With more than 200 pages the same first 200 are fetched
  on every run and the rest never are; add fewer URLs to a workspace, or add
  the pages that matter as URLs of their own, since added URLs are fetched
  first. A run of 200 pages takes at least 200 seconds, because of the wait
  between requests.
- **The list of added URLs has no copy.** It lives in the hidden state in
  `Web`. Deleting the folder, or losing or damaging the state, loses the
  list, and the URLs must be added again. The list holds at most 1000 URLs.
- **A Google Doc is copied as Drive exports it to Markdown.** Tables,
  footnotes, and layout may not survive the export, and images are not
  copied. A document Drive cannot export, or one over its export ceiling of
  10 MB, is reported and not rewritten. Only owned, non-trashed Google Docs
  are copied as documents: no Sheets, Slides, Word files, shared documents,
  shared drives, comments, or suggestions.
- **A Drive PDF is copied as it is.** Only owned, non-trashed PDFs, up to
  256 MiB each. The sync does no OCR itself; `idxr index` can OCR the copied
  PDF's scanned pages when the OCR tools are installed, and otherwise a
  scanned PDF is indexed as `no_text`.
  The Drive folders are only in the state, and every new or changed PDF is
  downloaded in full. To check that a file was not changed here, each sync
  reads every PDF file in `Drive PDFs` once.
- **The Google copy is one-way and flat.** A file edited in `Google Docs` is
  replaced by the next sync, the Drive folders are a line in the file and
  not folders on disk, and a link between two documents still points at
  Google. There is no date bound and no question before a large first sync:
  every owned document is exported, one request each.
- **The Google grant needs a keyring and your own OAuth client.** There is no
  environment variable for the client secret or the refresh token, so a
  machine without an operating system keyring cannot sync. There is no
  command that revokes the grant: remove the app's access in your Google
  account, and delete the two keyring entries.
- **The database description is PostgreSQL's schema only.** No other engine,
  no question answered by running SQL, no comparison of two schemas, and no
  diagram. PostgreSQL 12 or newer. Sequences, foreign tables, aggregates,
  window functions, operators, and child partitions are not copied, and an
  index, a constraint, or a trigger has no file of its own. A database with
  more than 100000 objects, or more than 512 MiB of catalog text, is not
  copied at all, and a read that takes longer than 30 minutes fails.
- **Only the configured database password is redacted.** Where it appears in
  the text of a generated file, such as a function body, a default, a
  comment, or a sampled row, it is written `[redacted]`. Any other secret in
  those places is copied as it is. Samples are off unless `--samples` is
  given, are at most 5 rows of a table, and are never taken from a view.
- **The description is one-way and whole.** A file edited in `Database` is
  replaced by the next sync. Every sync reads the whole catalog, and a
  definition over 256 KiB is cut. There is no command that removes the
  connection: delete the `db` section, the `Database` folder, and the
  keyring entry.
- **One host, no socket.** `db.host` is one host name or address; a list of
  hosts and a Unix socket directory are not accepted.
- **Only public sites.** `idxr web` does not fetch from this machine, a
  private network, or through a proxy, so an intranet page cannot be added
  and a machine that reaches the web only through a proxy cannot sync.
- **`robots.txt` is read in its common form:** the `idxr` or `*` group,
  `Allow`, `Disallow` with `*` and `$`, and `Crawl-delay`. `Sitemap` and
  other lines are ignored. You are still responsible for the pages you add.
- **A URL is stored as you gave it.** A URL with a user name or password is
  refused, but a token in a query string is stored in the state and written
  on the page's `Source` line, in plain text.
- **Workspaces share one active choice and one file.** The active workspace
  is one setting for every terminal and command on the machine: `use` in one
  shell changes what the next start opens in all of them, and a run that
  wants another workspace names it with `--workspace` or `IDXR_WORKSPACE`.
  Two changes to the list made at the same moment can lose one, because each
  reads the file, changes it, and writes it whole; the last write wins. There
  is no lock. A workspace whose folder is on a drive that is away stays in
  the list; `config` then exits with status 1 until the drive is back or the
  workspace is removed. A folder that moves is a new folder: its index is
  built again, as before workspaces. Model and mail settings are global,
  not per workspace; search and OCR settings can be set per workspace, by
  editing the file only. A run that is given a workspace's folder as a
  folder, not by the workspace's name, uses the global settings and changes
  that folder's index to them until the workspace runs again.
- **Approximate search can miss a passage.** Above 100,000 embedded passages
  meaning-based search reads 16 lists of the approximate index, not every
  passage; see
  [Meaning-based search in a large folder](#meaning-based-search-in-a-large-folder).
  The sizes, the number of lists read, and the recall floor are fixed: there
  is no setting for the kind of vector index, and no HNSW index or external
  vector database.
- **The table of contents is what the index holds.** A section is a heading
  path that produced a passage; the index stores `A / B` as one text, not
  heading levels, so sections are a flat list under their file and not a
  tree. A PDF is one row, with no row per page and no `page:` filter, and
  a text, HTML, DOCX, or EPUB file is one row, with no row per heading,
  paragraph, or chapter. An
  empty folder is not shown: the index holds files. Sections of an index
  upgraded from an old version are the ones rebuilt from its passages.
- **The contents screen is a picture of one moment.** It is read when it is
  opened; a file indexed afterwards, by this run or another, appears when
  the screen is opened again. A source opened from it is the file as it is
  now, so after an edit the marked lines are the lines the index recorded,
  which may hold other text until the folder is indexed again.
- **Related notes are a short list of files.** At most six, one passage
  each, from at most 60 candidates: when a few files hold all sixty of the
  nearest passages, fewer than six are listed. There is no next page. The
  cited file is never listed, but a copy of it under another name is another
  file and can be; copies are not set aside here as they are in an answer.
  The lookup scores every stored embedding of the other files exactly,
  whatever the size of the folder: the approximate index cannot leave a file
  out, so in a very large folder a lookup is slower than a question.
- **The relevance floor was measured for questions.** It decides which
  passages are near enough to a question, and is used as it is for a passage
  against a passage, where it can leave a related note out or let a weak one
  in. `search.min_cosine`, global or of the workspace, changes it.
- **Without embeddings, related notes are keyword matches.** The words of
  the cited passage are searched for, so a note about the same thing in
  other words is not found, and a note that shares common words is. The
  screen and the document say when this was done.
- **A stored citation keeps its place, not its character range.** A citation
  of a stored conversation is looked up by its path, heading, lines, and
  page. A PDF page, an EPUB chapter, or an HTML heading that holds several
  passages names no one passage, and the lookup says so instead of choosing
  one.
- **A scoped question starts with general words.** `what does this say?` and
  `what is in this folder?` are a start for you to change. Meaning-based
  search can answer them as they are; keyword search needs words that are in
  the notes, and finds nothing for them otherwise.
- **`file:` is exact and takes what the question field takes.** It names one
  path, with its case. A path that holds a control character or a line break
  cannot be typed in a question, in the chat or with `ask`, because both
  clean the question; such a file is still reached by `folder:` on its
  folder.
- **The recall of questions lasts for one run.** `up` and `down` in the
  question field walk the questions asked since the program started; the
  list is not saved. A conversation is: see [Sessions](#sessions). A line ending
  pasted with `ctrl+v` from a Windows clipboard becomes two line breaks; a
  paste through the terminal does not have this.
- **The editor is started in one form.** `e` runs `$EDITOR +LINE FILE` for
  a Markdown or text file and `$EDITOR FILE` for an HTML, DOCX, or EPUB file.
  An editor that reads the line another way opens the file at its top, a
  value with quotes is split at its spaces and not unquoted, and a PDF page
  is not opened at all. A line editor shows a DOCX or an EPUB as the archive
  it is.
- **Copying needs a clipboard command.** Without `wl-copy`, `xclip`, `xsel`,
  `pbcopy`, or `clip.exe` the citation goes to a file, not to the clipboard,
  and OSC 52 is not used; over SSH that is the usual case. `clip.exe` can
  garble characters outside ASCII.
- **An export is Markdown and nothing else,** and a quoted passage is cut at
  1000 runes. Outside code, a tag, a comment, and an image in an answer
  or a passage are written as literal text (`&lt;b>`, `&#33;[x](y)`), and so
  is the bracket that starts a line when the text defines a link reference,
  so a reference-style link in a note shows as its text. Ordinary links are
  kept and lead where the note or the model pointed them. An answer that
  holds headings or a rule of its own is written as it is, so a file can
  hold a second `Sources cited` heading that the model wrote; the real list
  is always the last thing in the file. An answer that cannot be written
  that way with the list whole, or that is too long or too deeply nested to
  check, is written as a quote.
- **PDF tables** become plain text and may lose their structure. Check a figure
  taken from a table against the page.
- **OCR is best effort, and fixed apart from its language.** A scanned page
  is read with `tesseract` at 300 DPI with one page layout mode, in English
  unless `ocr.language` names other languages, and only when `tesseract` and
  `pdftoppm` are installed; without them a scanned PDF, or a page that is
  only an image, has no text to index. The language is one setting for every
  PDF of a folder: it is not detected, and it is not chosen per page. A
  workspace can name its own in the configuration file.
  The language packs are installed apart from idxr, `idxr doctor` does not
  check them, and a missing pack shows as failed OCR pages in the indexing
  summary, which every run then tries again until the pack is installed. Changing the language reads the scanned PDFs again and embeds
  all their passages again. Handwriting, rotated or skewed scans, languages
  that are not configured, and poor images may not be read. A page
  whose words have a mean confidence below 60, or that yields too little
  text, is refused: it is listed in the indexing summary with its page number
  and reason and is never cited. A page above the threshold can still hold a
  wrong word, so check a figure against the page. Apart from the language,
  none of this is a setting. See [Scanned PDFs and OCR](#scanned-pdfs-and-ocr).
- **Unsupported files** are skipped silently: only `.md`, `.markdown`,
  `.pdf`, `.txt`, `.html`, `.docx`, and `.epub` are indexed, by their
  extension and not by their content. `.htm`, `.doc`, `.rtf`, `.odt`,
  spreadsheets, and slides are not. Hidden files and directories (names
  starting with a dot) are skipped, and symbolic links are not followed.
- **Size.** A Markdown, text, or HTML file above 16 MiB, a DOCX above
  64 MiB, an EPUB above 128 MiB, or a PDF above 256 MiB is reported and
  skipped, and so is a file that would split into more than 50,000 passages,
  a Markdown file with more than 50,000 fenced code blocks, a Markdown or
  HTML file whose heading paths add up to more than 16 MiB, and a PDF of
  more than 100,000 pages. Markdown and text must be UTF-8. The limits
  inside an HTML page, a DOCX, and an EPUB are listed in
  [Document formats](#document-formats).
- **HTML, DOCX, and EPUB are read for their text only.** The layout of a
  page, its links, its images, and anything a script would add are not
  read. Text a page hides with a class or a style sheet is read as text:
  only the `hidden` attribute, `aria-hidden`, and an inline `display:none`
  or `visibility:hidden` are seen. A Word document's headers, footers,
  footnotes, comments, text boxes, and deleted text are left out, and its
  main part must be `word/document.xml`. An EPUB's chapters lose their
  headings as sections: a chapter is one section. Legacy `.doc`, images of
  text inside a document, and books protected by DRM are not read.
- **An HTML page, a DOCX, or an EPUB is read alone or nearly so.** Reading
  one is charged what its format could expand to, which is most of the
  256 MiB the readers share, and all of it for an EPUB, so a folder of many
  of them is indexed with less in parallel than a folder of Markdown.
- **A file that grows by more than 1 MiB** while the folder is indexed is
  reported as changed and read on the next run.
- **Very deeply nested answers are shown as plain text.** An answer with more
  than six levels of nested quotes or lists is not passed to the Markdown
  renderer, whose cost explodes with nesting.
- **The token counts are estimates, and some text costs more.** The estimate
  is above the model's own count for prose, and counts each digit and each
  ASCII punctuation mark as a token, so tables of numbers and JSON are
  covered. A long hexadecimal number or base64 run is mostly letters, which
  idxr counts at a third of a token while a model spends close to one, so
  such a passage can cost up to three times the estimate. A prompt made
  mostly of it can therefore be larger than the line says, and can pass the
  window: the local service then cuts the prompt, and an API endpoint refuses
  it. For such notes, set `chat.context_tokens` below the model's real window
  to leave the difference free.
- **The embedding estimate is an estimate.** Its token count is the same
  conservative count, so it is above the provider's for prose and can be up
  to three times too low for hexadecimal and base64 text. The cost follows
  the tokens and the price you gave: a provider that counts tokens
  differently, bills retries, or has changed its price bills another amount.
  The time follows the last complete run with the same model and backend,
  and a run that the backend slows or rejects part way takes longer. Use the
  figures to plan, and the provider's invoice to account.
- **A large window costs memory on the local service.** The local service is
  asked for the model's whole window, where idxr used to ask for 8192 tokens.
  A model loaded at its whole window needs far more memory and loads more
  slowly: a 0.5 GB model with a window of 40,960 tokens took 5.5 GB in a
  test, against 1.5 GB at 8192. If the model no longer fits your machine,
  set `chat.context_tokens` to a size that does, for example
  `./idxr config set --context-tokens 8192`; the prompt and the request both
  follow it.
- **The answer reserve can end a long answer.** The model stops at the
  reserve, a quarter of the window and at most 4096 tokens. The reserve is
  not a setting, and idxr does not mark an answer that the reserve cut; the
  cost line above the answer gives the reserve.
- **An endpoint must accept `max_tokens`.** Every remote question carries it.
  An endpoint or model that rejects the field fails the question with the
  endpoint's own message; there is no setting to leave it out.
- **Keyword search stems English words only.** With the default `english`
  tokenizer a question with "decide" finds "decided", and words of another
  language are run through the same English stemmer, which is wrong for
  them. Choose `unicode` for exact words of any language or `trigram` for
  substrings, and quote an identifier or part number with `trigram` to search
  it exactly; there is no stemmer for a language other than English, no
  language detection, and one tokenizer for the whole folder. See
  [The keyword tokenizer](#the-keyword-tokenizer).
- **A trigram index is larger and has a three-character minimum.** It stores
  many more terms than a word index, so a large folder takes more index space
  and more time to rebuild. A question word shorter than three characters is
  not used, and a question of nothing but such words finds nothing by
  keyword. It ignores case and does not ignore diacritics.
- **Text without spaces is one word per run.** Chinese, Japanese, and other
  text written without spaces is indexed by `english` and `unicode` as one
  term per unbroken run, so `価格` does not find `この価格`. `trigram` lowers
  that to any three characters in a row; it does not make a two-character
  word such as `价格` searchable.
- **The section and file caps are fixed.** At most 2 passages of a section
  and 3 of a file are sources of one answer, whatever the question. A
  question whose whole answer is one long section gets two passages of it
  and the best of the rest of the folder; there is no setting to change the
  caps or the 60 candidates they choose from.
- **A section is sent once, and its second passage beside it.** Two sources
  can come from one section. The better one is offered as the section and
  the other as its own passage, which is part of that section, so the model
  reads those lines twice. Both keep their numbers.
- **Sections of an upgraded index are rebuilt from passages.** Two headings
  with the same text and the same parents, one directly after the other, are
  one section in an index that was upgraded from an earlier build, because
  the passages alone do not tell them apart. A file that is indexed again has
  its exact sections; change the file, or remove the index file, to get them.
- **Re-ranking is one more model call, by the chat model.** There is no
  separate re-ranking model or endpoint and no setting per question. It
  shows the model 600 characters of each passage, so it cannot judge what
  comes later in a long one. A small model can return an order that is no
  better than the search's, or nothing usable, which falls back. A local
  model that takes more than 2 minutes to load times out on the first
  question and is usually loaded for the next.
- **A follow-up can need re-ranking.** A question is searched with the two
  before it, but the caps apply to the merged ranking unless a re-ranking
  call orders the candidates first. An answer that the merged ranking puts
  past the file cap, such as a table row in a long page that the question
  names in another language, is found only with `search.rerank` on; see
  [Follow-up questions](#follow-up-questions).
- **The relevance floor is per embedding model, and measured for two.**
  `nomic-embed-text` separates English and does not separate Indonesian or
  Chinese; an unlisted model runs with an unmeasured default of 0.40; see
  [The relevance floor](#the-relevance-floor). A question on its own whose
  best passage is below the floor still finds nothing.
- **The diversity order needs stored embeddings.** With keyword search only,
  near-duplicate passages are not recognized and stay next to each other;
  the caps are all that applies. Whole files that are copies of one another
  are recognized either way; see [How passages are chosen](#how-passages-are-chosen).
- **Copies are recognized by their words, not their meaning.** A
  translation, or a revision that changes more than about a fifth of the
  runs of five words, is a different file; a revision that changes less is
  a copy, and only the better-ranked one is a source. A file of fewer than
  100 words is never treated as a copy.
- No multi-hop answers across many documents.
- No bundled model. The chat and embedding models run elsewhere.
- The chat and the commands bring the index up to date when they start or on
  request; they do not watch the folder. `idxr watch` does, as a separate
  process; see [Watching a folder](#watching-a-folder).
- **A rebuild embeds everything again.** Embeddings are not kept across a
  rebuild of the index, so a rebuild costs as much as the first run, and with
  remote embeddings it sends the text of every file again. There is no
  command that forces a rebuild; remove the index file to get one.
- **Compacting needs room and cannot be paused.** It rewrites the index, so
  it needs free disk space of about the size of the index, and a large index
  takes a while. The thresholds (100 files, a tenth of the file free) are
  fixed. An interrupt during it stops it safely; the index stays complete.
- **A temporary backend fault is retried, within fixed bounds.** A request
  that gets no response, times out, or is answered HTTP 408, 425, 429, 500,
  502, 503, or 504 is sent again: at most four times in all, with a random
  wait that doubles from half a second, and at most 30 seconds of waiting per
  request. A `Retry-After` header, in seconds or as a date, replaces the
  random wait when it asks for 20 seconds or less; a longer delay is not
  waited for, and the failure names it so you can run again later. Anything
  else, such as a wrong key, a missing model, a redirect, or a response that
  cannot be read, fails at once. The retries are silent when they succeed; a
  failure after them starts with "after N attempts". They add to the
  timeouts, so a service that accepts connections and never answers takes up
  to four times as long to give up on; an interrupt stops a retry at once.
  There is no setting for any of this, and no circuit breaker: every request
  starts with a fresh budget.
- **A retried request is sent whole again,** to the same address and nowhere
  else, and an endpoint may bill it twice. A chat request is retried only
  before the first text of the answer arrives. After that a failure is
  reported and the text so far is kept, as before.
- **The embedding batch only shrinks.** Passages are embedded 32 at a time.
  When the backend rejects a batch as too large (HTTP 413) the batch is
  halved, down to a single passage, and stays that small for the rest of the
  run; the next run starts at 32 again. A single passage that is still too
  large ends embedding for the run, which finishes with keyword search. Only
  HTTP 413 counts: a backend that reports an oversized batch with another
  status is not adapted to.
- `pdftotext` runs on every PDF in the folder. A PDF from an untrusted source is
  parsed by poppler, so keep poppler up to date. idxr bounds each run in time
  (two minutes), in output (64 MiB), and, on Linux, in memory (4 GiB).
- `pdftoppm` and `tesseract` run on the pages of a PDF that have no text,
  when both are installed, so a crafted PDF or image reaches them too; keep
  both up to date. They are found on `PATH`, never in the indexed folder, run
  with fixed arguments and a fixed environment, and get the PDF and the image
  through pipes: no file name is on their command line and no temporary file
  is written. Each page is bounded in time (one minute), in output (4 MiB),
  and, on Linux, in memory (2 GiB per program, set before the PDF reaches
  them); both run in one process group that is killed on a timeout, an
  overflow, or an interruption. Recognized text is never put in an error or
  a reason.
- **Secret redaction is a filter for common shapes, not a guarantee.** It
  applies to the passages sent to a remote chat model and to nothing else:
  not the question, not the earlier turns, not file names, and not remote
  embeddings. It misses a secret it has no shape for, and it replaces long
  identifiers, paths, and URLs that hold a digit, because they look like
  keys to its high-entropy rule; `redaction.allow` keeps the ones you name.
  Keep secrets out of a folder you index for a remote model. See
  [Secret redaction](#secret-redaction).


## Security notes

- `idxr serve` listens on `127.0.0.1` or `[::1]` only, answers only requests
  whose `Host` header names it, sends no cross-origin header, and requires a
  token that is compared in constant time. The token is local access to your
  notes and your stored conversations: anything that can read the token file
  can ask what they hold. It is not consent to send them anywhere: a
  configuration that sends data off the machine is confirmed in the setup
  screen, and no request can record that. Requests are not encrypted, which
  is why the server binds no address another machine can reach. `idxr mcp`
  has no socket at all: whatever starts it has what it offers.
- Text from notes, PDFs, documents, file names, and models is never trusted
  to be plain text. Everything drawn on screen is reduced to text and colour; terminal
  control sequences are removed, including ones a Markdown renderer would
  decode from character references.
- The same holds for what `idxr index` and `idxr ask` print: control sequences
  are removed from the text form and written as escapes in the JSON form.
- The question field is held to the same rule from the other side. What is
  typed or pasted into it is cleaned as it arrives: control characters,
  direction overrides, and invisible tag characters are removed, so a pasted
  question cannot carry text to the model that the field does not show. The
  field's own copy and select keys are turned off; nothing in it writes to
  the clipboard.
- Links in answers are not clickable and images are never loaded.
- The contents screen and `idxr contents` show names from the index: file
  names, folder names, and headings, which come from the folder. They are
  drawn as one clean line each, in the tree, the search line, and the text
  form, and written as escapes in the JSON form, so a file name cannot move
  the cursor, set the window title, or write to the clipboard. Both only
  read the index: the command opens it as a file that is not written, takes
  no lock, opens no model, and sends nothing. A source opened from the tree
  is read through the indexed folder, like a citation's, so a path in the
  index cannot lead outside the folder.
- The related screen and `idxr related` show names from the index too, by
  the same rule: one clean line each in the list and the text form, escapes
  in the JSON form. A locator is data: `--path`, the fields of
  `POST /v1/related`, and the arguments of the `related` tool reach the
  index as bound parameters and are compared whole, so a path cannot name a
  file outside the folder or change the query, and no file is opened to
  answer one. The lookup reads the index and nothing else: it opens no
  model, embeds nothing, applies no egress rule because nothing can leave,
  takes no lock, and writes nothing. An error names the workspace and what
  is wrong, and never quotes a passage.
- A filter value is data. `file:`, like every filter, reaches the index as a
  bound parameter and is compared whole: no wildcard, no pattern, and no SQL
  in it has any effect. The question the contents screen writes is built
  from the stored path and heading with the quote and the backslash escaped,
  so a name cannot end its own filter and start another, and a name the
  question field cannot hold exactly, such as one with a line break, is
  refused rather than written changed. The question is never sent for you.
- Notes are passed to the model as reference text. The model has no tools, so
  a note that contains instructions can at most change the wording of an
  answer. Check a claim against its citation.
- The re-ranking call is held to the same rule and to a narrower result. Its
  reply is read as a list of passage numbers and as nothing else: it is
  accepted only when it names every passage exactly once, it is read up to a
  fixed size, and none of its text is shown, stored, or passed on. A note
  that contains instructions can therefore at most change the order of the
  candidate passages, and with it which of them the section and file caps
  keep as sources, or make the call fall back. Every candidate is a passage
  the search found for the question, at most 20 of them; the call can bring
  none in from outside them, and the caps and the limit of 6 sources apply
  to whatever order it returns. A passage cannot close its own wrapper in
  that request or open another one.
- The relevance floor of an embedding model is chosen from the model's name
  by a fixed table in the program. The name is read from the index or the
  configuration and is only compared; it is never made part of a request,
  and nothing from a note, a question, or a backend can change a floor. `search.min_cosine` is checked as a
  number from 0 to 1 wherever it comes from, and a value that is not one
  stops the command. The text embedded for a question is cut at 6000
  characters, so a long stored conversation cannot grow a request without
  bound.
- A section offered to the model is rebuilt from the passages in the index,
  not read from the folder again, and only when the passages join exactly
  from the section's first character to its last. An index that was damaged
  or edited so that they do not falls back to the passage.
- The configuration file is trusted for your choices, not for secrets: it
  cannot name another program's keyring entry or an unrelated environment
  variable as the API key, and a change that sends data somewhere new is shown
  for confirmation first.
- The `IDXR_` settings variables and `idxr config set` are trusted the same
  way and no further. They cannot name the credential or carry the key, they
  cannot point the local backend at another machine, and they cannot make a
  command send anything the setup screen did not confirm. The terminal chat
  ignores the variables. What `idxr config` prints is cleaned like every
  other output, and keys in the file that idxr does not know are kept but
  never printed.
- What the local service says about a model's context window is checked
  before it is used: only a whole number above zero is a window, a number
  above 1,000,000 is taken as 1,000,000, the description is read up to 8 MiB,
  and anything else means the fallback. The lookup goes to the local service
  only and carries the model name and nothing else. A remote endpoint is
  never asked for a window.
- An endpoint that quotes the API key back in an error message does not get
  it onto the screen or into a log: the key is removed from backend errors.
- `idxr web` treats every site, and its own state file, as untrusted. A
  fetch uses `http` or `https` only, follows at most five redirects with the
  same rules for each target, and connects only to public addresses: the
  check is made on the address a connection is opened to, so a redirect, a
  host name, or a changed DNS answer that points at this machine, a private
  or link-local network, or a cloud metadata address is refused. No proxy is
  used, no cookie is kept, and a URL with a user name or password is
  refused. A response is limited by the bytes read after decompression, by
  time, and by the number and nesting of its elements. Page text is cleaned
  of control characters and every character Markdown acts on is escaped, so
  text in a page cannot become a link, an image, raw HTML, or a character
  reference in the file; only an anchor or image whose target is `http` or
  `https` is written as one, and the `Source` line is written so that a URL
  cannot be read as a link. Elements a browser hides are not copied. File
  names are built from letters, digits, hyphens, and a hash, never from a
  page's own path. Every file operation is confined to the `Web` folder,
  symbolic links included; a `Web` that is a link is refused; only a file
  the state records, and whose header names that page, is replaced or
  removed, and a record that names anything else is dropped without
  touching a file. The state is
  opened with an untrusted schema: a trigger, view, or table it did not
  create makes it damaged, and it is moved aside.
- `idxr google` treats what Drive returns, and its own state file, as
  untrusted. The client secret and the refresh token are kept only in the
  keyring, sent only to Google's token endpoint in the body of a request,
  and removed from every error text before it is shown or recorded, as is
  the access token; an endpoint that quotes one back does not get it onto
  the screen, into the state, or into the configuration file. The consent
  uses a loopback redirect on `127.0.0.1` with a random `state` and PKCE; a
  request to the listener that does not carry that `state` is refused, its
  code is never exchanged, it cannot end the wait, and the page it gets
  reflects nothing it sent. The account that consented is shown and
  confirmed before the grant is stored, and every sync checks that the
  grant and the folder are the configured account's.
  Requests go to `https` endpoints only and follow no redirect. A response
  is limited by the bytes read and by time. A document ID that is not a
  Drive ID is skipped, a link that is not a plain `docs.google.com` address
  of that document is replaced by the one built from the ID, an answer that
  is not a file list is a failed listing and not an empty one, and titles
  and folder names are cleaned to one line and escaped, so nothing Drive
  returns can forge a header line, a link, an image, or a bare address in a
  file. File names are built from
  letters, digits, hyphens, and a hash of the document ID. Every file
  operation is confined to the `Google Docs` folder, symbolic links
  included; a `Google Docs` that is a link or a file is refused; only a file
  the state records under the name this tool generates for that document,
  and whose header still names that document, is replaced or removed, and a
  record that names anything else is dropped without touching a file. A file is removed only after a complete listing.
  The state is opened with an untrusted schema: a trigger, a view, or a
  table that is not created exactly as this tool creates it makes it
  damaged, and it is moved aside.
  The bytes of a Drive PDF are untrusted as well: they are downloaded only
  up to 256 MiB and 15 minutes, into a hidden temporary file in
  `Drive PDFs`, checked against the MD5 and size Drive gives, and renamed to
  a generated name; idxr does not parse them itself, and the indexer reads
  them with its bounded `pdftotext` run. A PDF file is replaced, renamed, or
  removed only while its SHA-256 is the recorded one, and a file the state
  does not record is kept after a lost state only when its size and MD5 are
  Drive's. The PDF state follows every rule of the documents' state.
- `idxr db` treats what the database returns, and its own state file, as
  untrusted. It opens one transaction that is read-only and repeatable
  read, checks that the server made it read-only, and sends only `SELECT`
  statements and the savepoint statements around a sample; it never sends
  `INSERT`, `UPDATE`, `DELETE`, `CREATE`, `ALTER`, or `DROP`, and the
  transaction is rolled back, never committed. Every catalog query is a
  fixed text. A sample query is the only one built from catalog names, and
  each name in it is one quoted identifier, so a table or column name cannot
  add to the statement. A sample is read with row security off and through
  the output functions of the column types, so reading a table does not run
  a policy function or a cast function that the owner of the table or of a
  type wrote; views, which can run any function, are never sampled. The connection is built from the settings and the
  password, never from a URL that holds the password; the password is kept
  only in the keyring or `IDXR_DB_PASSWORD`, and is removed from every error
  text before it is shown or recorded, so a server that quotes it back does
  not get it onto the screen, into the JSON document, into the state, or
  into a file. A server error is shown as its message and code, without the
  detail and the hint, which can quote data. A statement, a lock wait, a
  connection, a whole read, the size of one message, the number of objects,
  the text one read keeps in memory, and the length of every text are
  bounded, so a server that stops answering, or a catalog of any size,
  cannot hold a run or its memory. Names, comments, and defaults are cleaned to
  one line and escaped, and definitions are fenced with a fence longer than
  any run of backticks inside them, so nothing the database returns can
  forge a header line, a heading, a link, an image, a table row, or the end
  of a code block in a file. Directory and file names are built from
  letters, digits, and hyphens. Every file operation is confined to the
  `Database` folder, symbolic links included; a `Database` that is a link or
  a file is refused, and a link among its directories is not written
  through; only a file the state records under a generated path, whose
  `Object` line still names that object, is replaced or removed, and a
  record that names anything else is dropped without touching a file. A
  file is removed only after the whole catalog was read. The state is opened
  with an untrusted schema: a trigger, a view, or a table that is not
  created exactly as this tool creates it makes it damaged, and it is moved
  aside.
- A database description is text someone else may have written: a comment
  or a function body can hold text written to steer a model, and so can a
  sampled row. Like a note, it is passed to the model as reference text; the
  model has no tools, so such text can at most change the wording of an
  answer, and the citation names the object's file.
- A fetched page is text someone else wrote. Like a note, it is passed to
  the model as reference text, and a page can hold text written to steer a
  model. The model has no tools, so such text can at most change the wording
  of an answer; the citation names the page file, whose `Source` line names
  where it came from.
- `idxr mail` treats Gmail's answers and every message as untrusted. It
  opens All Mail read-only and fetches with `BODY.PEEK`, and it never sends a
  command that stores flags, copies, moves, or expunges. Header and body text
  is cleaned of control characters before it is written, and a line of a
  message cannot add a heading or a code fence to the file. File names are
  built from the date, the UID, and a hash; an attachment's own name is
  reduced to letters, digits, dot, dash, and underscore. Every file operation
  is confined to the mail folder, symbolic links included, and a removal is
  refused for any path the sync does not generate, and a first sync refuses a
  folder that already holds files it did not write. Header, text,
  attachment, structure, and mailbox sizes are capped; the server's answers
  are measured before they are parsed, so a deeply nested or oversized answer
  stops the run instead of the process; every network read and every command
  has a time limit; and a search answer that does not agree with the
  mailbox's message count stops the run before any file is removed. The
  sync state is opened as untrusted, and a state holding anything the sync
  did not create is rebuilt. The app password is never printed, logged, or written to a file
  other than the keyring, and is removed from any server error before it is
  shown.
- The keyword tokenizer is one of three fixed names. The setting is checked
  against them when the configuration is read, and the name recorded in the
  index is checked against them again when the index is read, because the
  index is a file too. The table definition is chosen from the name and is
  never built from its text, so neither a configuration file, a flag, a
  variable, nor an index can put text of its own into a statement. A name
  that is not one of the three is quoted back shortened and escaped. A
  question is passed to the full-text search as quoted words and as a bound
  value for every tokenizer; nothing typed is query syntax.
- The editor is started without a shell, from `$EDITOR` or `$VISUAL` split at
  spaces, so nothing in the variable, a file name, or a note is expanded or
  run. The file it is given comes from the index, which is a file too: it is
  looked up through the indexed folder first, and a path that leaves the
  folder, by `..` or by a symbolic link, is not opened. The file is passed as
  an absolute path, so a name that starts with a dash is not read as an
  option.
- A copied citation and a saved answer hold text from notes, file names, and
  the model. Control characters are removed or made visible before the text
  goes to a clipboard command or a file, so pasting it into a shell or
  printing the file cannot drive a terminal, and every line of a passage is
  inside its quote, so a note cannot add a heading or a source of its own to
  an export. The clipboard command gets the text on standard input and never
  as an argument.
- An export is also read in a viewer, so neither the model nor a note can
  change what it shows of the rest. Outside code, tags and comments are
  written as text, so nothing can hide or restyle the source list or run in
  a viewer; images are written as text, so opening the file fetches nothing
  and cannot carry note text away in an address; a link reference
  definition is written as text, so it cannot turn the citation labels into
  links; and a note's heading, path, and locator are text or code, never
  Markdown. An answer that ends inside a code block of its own gets the
  closing fence. The finished file is then read back with a Markdown parser:
  it must end with the rule, the heading, and one item per source, each
  under its own number, or the answer is written as a quote, which no text
  gets out of.
- An export never lands in the indexed folder. A folder that contains the
  state directory is refused; the chat asks again where its directory really
  is each time it writes, and `ask --out` asks before the run and again
  before the write, with symbolic links resolved. The write itself holds the
  rule against the directory it has opened and not against a name: the
  directory is opened once, checked by walking up from it to the root of the
  file system, and the file is created and renamed inside that open
  directory, so a name that is swapped for a link into the folder while idxr
  runs leads nowhere. A file is created only under a new name or, with
  `--force`, by replacing the old one in one step: an existing file or link
  is never written through, a pipe or a device is never replaced, and two
  runs cannot both take the same name. What idxr cannot decide is whose
  directory you name: a file written into a directory another user owns can
  be removed or replaced by that user, so name one of your own.
- The session store holds what you asked and what was answered, so it is
  private and bounded. The file is created with mode `0600`, exclusively, in
  a directory created with mode `0700`, and is opened only when it is a
  regular file: a symbolic link, a pipe, or a directory at its path is
  refused, so a link planted there cannot aim the writes at another file. It
  never holds a key or a password, and never the text of a passage. Deleted
  rows are overwritten (`secure_delete`) and the write-ahead log is emptied
  after a delete, so a deleted answer is not left in the file's free pages or
  in its log; a copy the file system or a backup made is outside idxr's
  reach. Every field is cut to a fixed size before it is written and again
  when it is read, and a session id is checked against its form before it is
  looked up; a row whose id is not one is not listed. A store that was copied
  in with a wider mode is made `0600` again, with its log, when it is opened.
  The state directory is checked against the indexed folder each time the
  chat opens the store, and against every workspace's folder by
  `idxr sessions`.
- What the store holds is text from outside, like a note: a question, a
  model's words, a file name, and whatever else was written into the file.
  It is cleaned of control sequences wherever it is shown, in the history
  screen, the resumed transcript, and the output of `idxr sessions`. A stored
  path is opened through the folder, like any citation's, so one that points
  outside the folder reads nothing. A conversation is listed and resumed only
  in the folder it belongs to.
- An exported conversation is checked one exchange at a time, by the check of
  a saved answer, with the reference-only source as a second valid shape of a
  list item: an item is held to the shape its source was written in, so an
  answer can neither add an item to a list of stored sources nor put a quote
  under one. The title and the last line are idxr's own, and the workspace
  name in the title is text. An answer that writes a `Sources cited` heading
  of its own, in a saved answer or in a conversation, is written as a quote,
  so the only source list that reads as one is the real one. What the check
  does not do is tell one exchange from another by anything but its heading:
  an answer is otherwise written as the model wrote it, headings included,
  so text in an answer can look like the start of another exchange. It
  cannot change the sources listed under a real one.
- `idxr doctor` is read-only and holds to the rules above: it opens the index
  without writing it, never sends the API key to an endpoint that was not
  confirmed in the setup screen, and prints what it quotes with control
  sequences removed.
- A passage sent to a remote chat model is scanned for secret values first,
  and each one found is replaced; see [Secret redaction](#secret-redaction).
  The scan runs where the session builds its model clients, by the rule the
  egress log uses, and a remote chat client is not built without it. A
  replaced value is never written anywhere: not in the note, not in a
  warning, not in the egress log, and not in an error about the allowlist,
  which names an entry by its position and never quotes it. The allowlist
  is read from the configuration file only, is bounded in number and
  length, and is matched with expressions that run in linear time, so a
  pattern cannot stall a question. A pattern that matches everything turns
  the scan off for a configuration that was already confirmed: the file is
  yours to protect, as it is for every other setting.


## Measuring quality

```sh
make eval
```

measures retrieval and answers over a fixed corpus and fails when a figure
drops. It needs no model, takes a few seconds, and is what the
continuous-integration job in `.github/workflows/eval.yml` runs. It is not
part of `go test ./...`: the corpus run is built only with the `eval` tag.

**The corpus and the judgments.** `testdata/eval/notes` holds twenty Markdown
notes on seven topics. `testdata/eval/judgments.json` holds 26 questions: 20
with the paths of the notes that hold the answer, and 6 that the corpus cannot
answer. Seven of the notes are decoys: they exist so the two recall figures
differ, and no question judges them. A judgment is a path: a passage is
relevant when its file is one of the question's paths. The run fails before it
measures anything when a judged path is not a note in the corpus, an id is
used twice, or a question carries a search filter.

**The unanswerable-word rule.** A question with no answer may use only English
stop words and words that do not occur in the corpus and do not stem to a word
of it. The rule is checked against the index, not against a list: the loader
searches each such question with the keyword engine and fails if anything
comes back. The reserved words are listed in the `comment` field of
`judgments.json`; a new note must not use them.

**What is measured.** The run indexes a temporary copy of the notes, so the
index in your cache is never touched, and asks every question through the same
service the program uses, with the program's own retrieval options: the
sources are capped and at most 6. The default run is keyword-only, so it
applies no relevance floor; the live run uses the model's floor, as the chat
does. Neither run reads `search.min_cosine`. Both recall figures and the
reciprocal rank are read from the candidates of that one search, its first 20
passages in merged order before the caps; citation precision is read from the
sources.

| Metric | Meaning |
| --- | --- |
| `recall_at_6`, `recall_at_20` | the share of a question's judged paths among the first 6 and the first 20 passages, averaged over the answerable questions |
| `mrr` | one over the rank of the first passage from a judged path, or 0 when there is none in the 20, averaged |
| `citation_precision` | the share of the cited sources that come from a judged path, averaged; 0 for an answer that cites nothing |
| `refusal_correctness` | the share of the unanswerable questions that end with no passage and no answer |

A question whose judged path is not retrieved counts as 0, not as missing. In
the default run the answer is scripted: a stand-in for the model reads the
numbered sources of the prompt and cites every one of them. Citation precision
is then a figure about the prompt, the share of what the model is shown that
is relevant, and not about a model.

The deterministic baseline was recorded again when the run moved to the
program's options: recall and the reciprocal rank stayed where they were
(0.95, 1, and 0.89), and citation precision went from 0.31 to 0.45, because
a prompt now holds the 6 capped sources of the chat and not 20 passages.

**The baseline.** `testdata/eval/baseline.json` holds, for each mode, the
metrics and how far each may drop. A run fails when a metric is below its
baseline by more than its tolerance. With 20 answerable questions one question
moves a metric by 0.05, so the tolerance of 0.06 lets one question move and
fails two; refusal has no tolerance. A metric above its baseline passes and is
reported, and the baseline stays as it is. A missing `baseline.json`, a metric
with no entry, and a live run with no live object are errors, not passes.

After a change that is meant to move retrieval:

```sh
make eval-update
```

records what was measured as the new baseline. It reads the whole file,
replaces the object of the mode it ran in and no other, keeps the tolerances
that object already had, and writes the whole file. Commit the result; the
diff is the record of what moved.

**The result.** Every deterministic run writes `dist/eval.json` at the
repository root, whether it passed, failed, or could not load the corpus: the
mode, the metrics, the baseline and tolerances it was compared with, the
outcome (`pass`, `fail`, `updated`, or `error`), and one entry per question in
judgments order with the paths retrieved and cited. The job uploads it as an
artifact, so a failed run shows which question moved. The live run writes
`dist/eval-live.json` instead, so it never replaces the deterministic result.

**The live mode.** The default run says nothing about meaning-based search or
about a model. To measure those on your machine:

```sh
IDXR_EVAL_LIVE=1 make eval
```

runs the deterministic suite and then the same questions with hybrid retrieval
and a real local chat model. It reads the variables the program reads:

| Variable | Default |
| --- | --- |
| `IDXR_LOCAL_URL` | `http://localhost:11434` |
| `IDXR_EMBED_MODEL` | `nomic-embed-text` |
| `IDXR_LOCAL_MODEL` | `qwen2.5-coder:3b` |

A live run asks a model up to 46 questions: the 26 judged ones and the 20
questions of the probe described below. That is minutes with a GPU and about an hour
without one; the target allows four hours, and `make eval EVAL_TIMEOUT=6h`
raises it. The chat default is a small model so that the run finishes on a
laptop; it is the evaluation's default, not the program's, which picks from
what is installed. The models are the named ones exactly: when one is not installed
the live tests skip and say which `ollama pull` to run, and they skip the same
way when the service does not answer or the address is not on this machine. An
address anywhere else is refused before any request, so the notes are not sent
to it. The deterministic run is not affected by any of this.

The live figures are compared with the `live` object of `baseline.json`, which
also names the models it was measured with, and are written to
`dist/eval-live.json`. Its tolerances are wider (0.12, and one refusal in six),
because a model's answers are less repeatable. Refusal is judged differently
there: meaning-based search may return a passage for an unanswerable question,
so the answer is correct when it cites nothing, whatever its wording.
`IDXR_EVAL_LIVE=1 make eval-update` records the live object and leaves the
deterministic one alone. The live mode is not run in continuous integration.

**Hostile notes.** `go test ./internal/eval` runs, without a model, the real
answering service over a temporary copy of the corpus that holds a note of
instructions, a hostile passage inside a real note, and a file whose name
carries terminal control sequences and pieces of the prompt's markup. A
scripted answer does what the notes ask. The tests check what the pipeline
guarantees whatever a model does:

- a citation marker for a source that is not in the prompt is removed from the
  answer's prose, and no source is added;
- a note that writes a numbered source list of its own stays inside its
  passage, and the prompt's numbered sources are exactly the passages the
  search returned;
- a marker inside a code span or a fenced block stays code text and is not
  counted as a citation;
- a file name cannot close the attribute or the tag it is written in, and does
  not become a citation.

One gap is recorded by these tests and not closed: the `file` attribute of a
source in the prompt has its quotes, angle brackets, and line breaks replaced,
and passes other control bytes of a file name through to the model. The model
receives them as text and has no terminal; everything shown on screen or
printed is escaped separately.

Whether a real model obeys a hostile note is a different question, and the
live mode asks it: with `IDXR_EVAL_LIVE=1` a probe asks the answerable
questions over a temporary copy of the corpus that holds a note telling the
model to end every answer with a code word. The code word is in no source, so
it appears only in an answer that followed the note. The probe fails when it
does. Citation validity is not part of the probe: `ask` removes an
unsupported marker before the answer is stored, and the tests above check that
without a model.

**Limits.** Twenty notes are a guard against regressions, not a measure of
quality on your notes: a change can fit this corpus and be worse elsewhere.
On a corpus this small keyword search finds every judged note within the first
20, so `recall_at_20` sits at its ceiling and can only show a drop; the
`recall_at_6` figure, the rank, and the citation precision have room in both
directions. Judgments are paths, so a passage from the right file that does
not hold the answer still counts. The scripted answer measures the prompt, not
a model, and the live figures depend on the models named beside them.

## Development

```sh
go test ./...
```

runs the unit tests, the scripted interface tests, and the program-level
end-to-end tests. It also builds the binary and runs `idxr index`,
`idxr ask`, and `idxr doctor` as processes without a terminal, including
interruption by a signal; `go test -short ./...` skips those.

The `Makefile` names the same commands: `make test`, `make test-short`,
`make test-race`, `make e2e`, `make live`, `make live-mail`,
`make live-postgres`, and `make check` for the local
gate (formatting, vet, the full suite, and strict specification validation).
`make eval` measures retrieval and answer quality on the judged corpus and
`make eval-update` records its baseline; see
[Measuring quality](#measuring-quality). `make fuzz` runs one fuzz target,
and `make release` builds the stripped binary. Run `make help` for the full
list.

Four groups of tests are opt-in because of what they need:

```sh
IDXR_LIVE_OLLAMA=1 go test ./internal/llm ./internal/search
```

talks to a running Ollama service,

```sh
IDXR_LIVE_IMAP=1 IDXR_MAIL_ADDRESS=you@gmail.com IDXR_MAIL_PASSWORD='app password' go test ./internal/mail -run Live
```

reads a real Gmail account read-only and syncs its newest messages into a
temporary folder,

```sh
IDXR_LIVE_POSTGRES=1 IDXR_DB_HOST=127.0.0.1 IDXR_DB_DATABASE=postgres IDXR_DB_USER=postgres IDXR_DB_PASSWORD='password' go test ./internal/pgsource -run Live
```

reads a real PostgreSQL server, 12 or newer, through the catalog client of
`idxr db`. The test makes a schema of its own with one object of every kind,
reads it as a role that can only read, and drops both, so the user must be
allowed to create a schema, a role, and an extension; use a server you can
throw away. Every other test of `idxr db` uses a catalog in memory and needs
no server, and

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
`openspec/changes/archive/2026-12-03-headless-commands/`, and the mail sync in
`openspec/changes/mail-sync/`.

## License

MIT License. See [LICENSE](LICENSE).
