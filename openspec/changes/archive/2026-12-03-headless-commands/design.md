# Design

## Context

See `proposal.md` for motivation. The answer pipeline is now `internal/ask`.
The terminal package still owns everything needed to start a run:

- the configuration file path and loading (`cmd/idxr`, `internal/config`);
- the folder checks and the index open (`internal/tui/app.go:280` and `:300`);
- the model clients and their warnings (`internal/tui/app.go:67`);
- the rule that a remote configuration must have been confirmed on this
  machine, recorded next to the index (`internal/tui/app.go:475`).

`cmd/idxr` has only the interactive flags: `--version`, `--setup`, and
`--render-check`. A non-interactive run cannot reach any of this without
importing the terminal package.

## Goals / Non-Goals

**Goals:**

- Two commands that run without a terminal and reuse the existing pipeline.
- Output and exit status a shell script can rely on.
- One implementation of the setup both entry points use.
- No change to the interactive interface.

**Non-Goals:**

- Editing the configuration from the command line. That is the next change.
- A diagnostics command, a watch mode, a server mode, or new backends.
- Rendering Markdown to a terminal outside the interface.
- Supporting a first run with no configuration. Setup stays the only writer of
  the configuration file.

## Decisions

### Two subcommands, and the interactive default stays

```text
idxr [flags] [folder]      interactive, as today
idxr index [folder]        update the index and print a summary
idxr ask [question]        answer one question
```

`index` and `ask` are recognised only as the first argument. Any other first
argument is the folder for the interactive interface, as today. A folder
literally named `index` or `ask` is given as `./index`. Flags belong to the
command that follows the subcommand.

Alternatives: flags on the interactive command (`--index-only`, `--ask`) were
rejected because a flag and a folder share one positional space, and the
combination grows confusing. Separate binaries were rejected because the tool
is distributed as one file.

### One shared setup package: `internal/session`

```go
type Options struct {
	ConfigPath string // empty means the user configuration directory
	CacheBase  string // empty means the user cache directory
	Folder     string // overrides the configured folder for this run
	Getenv     func(string) string
	SecretsFor func(account string) llm.SecretStore
	PDF        extract.PDFExtractor
}

type Session struct {
	Config   config.Config
	Root     *os.Root
	RootPath string
	Store    *index.Store
	Engine   *search.Engine
	Chat     llm.Chat
	Notes    []Note // non-fatal warnings for the caller to show
	Rebuilt  bool
}

func Open(opts Options) (*Session, error)
func (s *Session) Close() error
```

`Open` performs the steps the terminal does today, in the same order: load the
configuration, resolve the folder, check that it does not contain the cache or
configuration directory, open the root and the index, build the model clients,
and apply the egress rule. The egress refusal is a typed error so the terminal
can open its setup screen with the existing message, and a command can print
the same reason with the setup instruction.

The terminal's `openIndex`, `useBackends`, `checkFolder`, and `buildBackends`
become calls into this package. Screen state, counts, and rendering stay in the
terminal.

Alternatives: duplicating the setup in `cmd/idxr` (two copies of a security
rule), or importing `internal/tui` from the command (pulls the terminal toolkit
and its setup screen into the headless path). Both rejected.

### A configuration is required; setup is the only writer

Both commands require an existing configuration file. Without one they exit 1
with a message that names `idxr --setup`. `index` could run on defaults, but
then the index would be built with settings the setup screen might change, and
the tool would have two sources of truth for one folder. The next change adds
command-line configuration; this one keeps one writer.

### A folder given to a command applies to that run only

`index <folder>` and `--folder` (both commands) use the resolved path for this
run and do not rewrite the configuration. The index is keyed by that path, as
it is today. The egress confirmation lives in that folder's index, so a remote
configuration pointed at a different folder is refused until setup has
confirmed that folder.

### `ask` updates the index first

By default `ask` runs the same incremental update the terminal runs at start,
with a summary on standard error. `--no-index` skips it and fails when no index
exists. This matches what a person sees in the interface and keeps a cron job
correct with one command.

### Exit status

| Status | Meaning |
|---|---|
| 0 | the index run finished, or an answer was produced |
| 1 | a runtime failure: configuration, folder, index, backend, egress |
| 2 | a usage error: unknown flag, missing or empty question, extra argument |
| 3 | `ask` found no passage |
| 128 + signal | interrupted, 130 for SIGINT and 143 for SIGTERM |

A model that fails before producing text exits 1. A partial answer cut off at
the size limit exits 0 with a warning. A model that produces no text exits 1.
No passage is a completed search, so it has its own status.

### Text output

`index` writes one summary line to standard output, in the same words as the
interface summary, and one line per problem to standard error.

`ask` writes the answer as plain text, then a blank line, then one line per
cited source: `[1] notes/pricing.md lines 14-38 Pricing > Floor`. Warnings and
progress go to standard error. Nothing is written to standard output when the
status is not 0.

### JSON output

`--json` writes exactly one document to standard output, even on failure, so a
caller always has something to parse.

```json
{"version":1,"command":"index","folder":"/abs/notes","files":4,"passages":12,
 "total":5,"indexed":3,"unchanged":2,"removed":0,"cancelled":false,
 "rebuilt":"","warning":"","problems":[{"path":"scan.pdf","status":"unreadable","reason":"..."}],
 "error":""}
```

```json
{"version":1,"command":"ask","question":"...","outcome":"answered",
 "mode":"keyword","answer":"Tiers with a floor [1].","model":"llama3.2",
 "citations":[{"number":1,"path":"notes/pricing.md","locator":"lines 14-38",
   "first_line":14,"last_line":38,"page":0,"heading":"Pricing > Floor",
   "text":"..."}],
 "warnings":[],"error":""}
```

`outcome` is one of `answered`, `too_long`, `no_passages`, `no_model`,
`model_failed`, `model_empty`, `search_failed`, or `interrupted`. A failure
sets `error` and a non-zero status. Keys are stable; `version` moves only for a
breaking change.

### Standard streams and signals

Progress and every human message go to standard error, so standard output is
safe to redirect. `--quiet` silences progress, not warnings or errors.

The commands cancel through a context on SIGINT and SIGTERM, wait for the run
to stop, and exit with the signal number added to 128. Indexing already writes
one transaction per file, so a cancelled run leaves a usable index. `ask`
prints no partial answer to standard output; with `--json` the partial text is
in the document.

## Decisions Made During Implementation

These were open when the tasks were written. Each was decided without asking
and is recorded here for review.

- **`session.Options` has three fields the sketch above lacks.** `Config` lets
  the terminal pass the configuration it has already loaded or has just saved,
  so the file is not read twice. `Confirmed` says the setup screen has just
  confirmed the egress choices; only the terminal sets it, and no flag or
  environment variable reaches it. `MustExist` is `--no-index`. `Session` also
  carries `Embedder`, and has `Apply` (the one function that decides the egress
  rule and builds the model clients) and `Indexer`.
- **The egress rule is checked before the model clients are built.** The
  sketch lists the clients first. Checking first means an unconfirmed
  configuration does not even read the API key. When the folder has no index
  there can be no confirmation, so that case is refused before the index file
  is created: a refused run writes nothing at all. The terminal shows the same
  sentence as before.
- **`--no-index` never creates or replaces an index.** An index file that was
  created but never filled, or one written by another version, counts as no
  index. The other version's file is left in place.
- **`error` is set exactly when the status is not 0**, including status 3. A
  script can test either. `outcome` has one value beyond the list above,
  `error`, for a run that failed before the question was asked (configuration,
  folder, egress, usage).
- **A stream that breaks after some text is a failure**: status 1, outcome
  `model_failed`, nothing on standard output, the partial text in the JSON
  document. The design covered a failure before any text and a cut-off at the
  size limit, not this case. An incomplete answer is not a result a script
  should take for an answer.
- **When no answer is written but passages were found** (`no_model`,
  `model_failed`, `model_empty`), the JSON document lists those passages in
  `citations`, as the interface shows them. The status stays 1.
- **An answer that cites no source lists every passage the model was given**,
  with a warning, as the interface does.
- **A cancelled `index` writes its summary to standard error**, and nothing to
  standard output in the text form, so standard output holds a summary only
  for a run that finished.
- **The text summary ends with the problem count** (`..., 2 problems.`) and
  names the folder by its full path, not with `~`, so the line is the same for
  every user of a script. `ask` prints the same line on standard error and
  does not list each problem file; `index` does.
- **The `index` document has one `warning` string**, as in the sketch: the
  embedding failure, the size warning, and an unusable backend address are
  joined into it.
- **Questions are limited to 2000 characters**, the limit of the interactive
  input, and standard input is read up to a bound. Control characters and
  direction marks are removed from the question before it is searched for,
  sent to the model, or echoed. A longer or empty question is a usage error.
- **Output is cleaned for a terminal.** The text form and every line on
  standard error pass through `safetext`. A JSON document keeps the text
  exactly and writes the characters a terminal acts on (DEL, C1 controls,
  direction overrides, invisible tags) as `\u` escapes, which a parser reads
  back unchanged (`safetext.JSON`).
- **Flags come before the folder or the question**, as the standard flag
  parser reads them, and `--` ends the flags. A flag after the question is a
  usage error rather than part of the question.
- **`--help` prints to standard error and exits 0**, and writes no JSON
  document even with `--json`: help is not a run.
- **A usage error with `--json` still writes a document** when `--json` can be
  found among the arguments before `--`.
- **A second signal ends the program at once** with 128 plus its number and no
  document. The first one cancels and waits, as designed.
- **Reading the question from standard input can be interrupted**, so a pipe
  that never closes does not hold the command.
- **With no chat model, `ask` exits 1 even when the search finds nothing**, as
  the specification's scenario says, instead of 3. Status 3 means a model was
  there and no passage was.
- **An empty `--folder` is a usage error**, not a request for the configured
  folder: an unset variable in a script must not index or query another
  folder than the one meant.
- **Overlapping runs wait for each other.** An independent review ran several
  commands at once and got `database is locked` and a failed schema creation.
  One run now writes an index at a time (`write.lock` next to the index, held
  for the indexing run), and opening an index is serialised (`open.lock`, held
  only while opening). A rebuild takes `write.lock` after releasing
  `open.lock`, waits for the writer, then checks the schema again, so it never
  removes an index under a running writer; the wait uses the command's
  context, so a signal ends it. Both are advisory file locks, so a killed run
  leaves nothing held. The terminal goes through the same code. Where the
  platform has no such lock (Windows) the earlier behaviour remains: a run can
  fail with a busy database, and the index is not damaged.
- **The API key is removed from backend error messages** (`internal/llm`).
  The commands print those messages to standard error and into the JSON
  document, which a scheduled job may log; an endpoint that quotes the
  Authorization header would otherwise put the key there. This covers an error
  event inside a stream as well as an HTTP error body.
- **A run that may not write leaves an unfilled index alone.** `--no-index`
  refuses a zero-byte index file before it is opened, because opening it would
  write the schema into it. An index that exists but was never filled is
  refused the same way, and neither is replaced.
- **The fail-closed confirmation has a test.**
  `TestApplyFailsClosedWhenTheConfirmationCannotBeRecorded` makes the record
  impossible, then expects the refusal, the warning, and no client.
- **Saving settings for the same folder is stricter in the terminal.** When
  the confirmation cannot be written next to the index, a remote
  configuration is now refused and the setup screen opens again; before, the
  terminal warned and went on. Both entry points go through one function, and
  that function fails closed.
- **A rebuilt index needs a new confirmation.** The confirmation lives in the
  index, so a version change that recreates the index removes it, and a
  remote configuration is refused in the commands until setup is run again.
  This was already so in the terminal, where a person is present. It is kept:
  carrying a confirmation over from a file this version cannot read would
  weaken the rule. Confirming a folder given with `--folder` means running
  setup for it, which makes it the configured folder; the next change, on
  command-line configuration, is the place to improve that.
- **The process tests run in a plain `go test ./...`** and are skipped with
  `-short`. They need only the Go toolchain, unlike the terminal tests, which
  stay behind `IDXR_E2E=1`. One of them runs every command in the README
  section and compares the documented JSON keys with the program's.
- **`llmtest.Server` gained `BlockEmbed`**, test support for interrupting a
  run in its embedding phase at a known point.

## Risks / Trade-offs

- The setup extraction touches the interactive path: the recorded screens and
  the terminal tests must pass with no edit, and the egress message stays the
  same sentence.
- The egress rule could drift between the two entry points: it moves into one
  function, and both call it.
- A folder named like a subcommand: documented as `./index`; the interactive
  path is unchanged for any name with a slash or a dot.
- `ask` could wait on a terminal: standard input is used only when it is not a
  terminal and no argument is given.
- JSON keys become a contract: a test compares the exact key set, and the
  `version` field is the escape hatch.

## Migration Plan

No data, configuration, or index migration. The new commands use the existing
configuration and index. Rolling back removes the commands; nothing on disk
changes.

## Open Questions

None for this change. Command-line configuration, which would remove the need
for a terminal setup before the first headless run, is the next change.
