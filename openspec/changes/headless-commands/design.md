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
