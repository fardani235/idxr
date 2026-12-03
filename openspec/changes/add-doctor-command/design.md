# Design

## Context

See `proposal.md` for motivation. The pieces a doctor needs already exist, but
`internal/session.Open` is not one of them: it creates the index when it is
missing and it applies the egress rule by opening the store. Doctor must work
without a configuration and must not create or change anything, so it reads
the configuration and the folder directly and opens the index only when the
file exists.

What it can reuse: `config.Load`, `index.ResolveRoot`, `index.CacheBase`,
`index.Location`, `index.CheckOutside`, `extract.Walk`, `extract.FindPdftotext`,
`llm.NewLocal` and its model list, `llm.NewRemote` and its `Check`, and the key
resolution in `internal/llm`. The integrity check and the disk probe are new.

## Goals / Non-Goals

**Goals:**

- One report that answers "can this machine index and answer, and what is
  missing".
- The same report for a person and for a script.
- No side effects: no index build, no configuration write, no file in the
  folder touched, no note text sent anywhere.

**Non-Goals:**

- Repairing anything. There is no `--fix`, no re-index, no keyring write.
- Checking the answer quality, the corpus content, or the models' output.
- Replacing the setup screen or the commands' own errors.
- A server or a watch mode.

## Decisions

### A report of checks, with injected probes

```go
package doctor

type Status string // "ok", "warn", "fail", "skip"

type Check struct {
	Name   string
	Status Status
	Detail string
	Hint   string
}

type Report struct {
	Checks []Check
}

func (r Report) OK() bool // no fail
```

`Run(ctx, Options)` builds the report. `Options` carries the paths, the binary
version, the environment and keyring hooks, the PDF extractor, and a `Probes`
struct of function fields that default to the real implementations. A test
replaces only the probes it needs: no model service, no keyring, no fixed disk.

### The checks, in report order

| Check | Probe | `fail` | `warn` | `skip` |
|---|---|---|---|---|
| runtime | binary version, Go version, OS and architecture | never | never | never |
| configuration | `config.Load` and `Normalize` | missing or invalid | never | never |
| folder | resolve, open, count supported files with `extract.Walk` | missing, not a directory, unreadable, inside the cache or configuration directory | no supported files | no configuration |
| pdftotext | `extract.FindPdftotext`, then `-v` for the version | never | not installed, or no version | never |
| index | read-only open, schema, counts, integrity | cannot be read, or integrity fails | absent, or written by another schema version | no configuration |
| disk | free bytes on the cache filesystem | below 1 MiB | below 256 MiB | unsupported platform, or no usable directory |
| local service | `Local.Models` with a timeout | unreachable while chat is local | unreachable while only embeddings are local, or a model is missing | configuration does not use it |
| chat model | none, local model presence, or remote `Check` and key | configured model missing, endpoint fails, or no key | never | no configuration |
| embedding model | hybrid: model presence, `search.VectorState` | embedding model missing while hybrid is configured | model changed, index stale, or the last embedding run failed | keyword mode, or no configuration |

A check is `ok` when its probe succeeds. Details are short sentences a person
can act on; the hint names the command that fixes it (`ollama pull ...`,
`idxr --setup`, `idxr index`).

### No configuration is a reported state, not a crash

Without a configuration the configuration check is `fail`, and every check
that needs it is `skip` with "no configuration". The runtime, `pdftotext`, and
disk checks still run, so the report is useful before the first setup and on a
fresh machine. The exit status is 1.

### The index is opened read-only

`internal/index` gains `OpenReadOnly(path)` and `Store.QuickCheck(ctx)`.
Read-only means `mode=ro` in the data source name and no journal pragma, so
the database file is not written and is not checkpointed on close. The folder
path and the schema version are read the same way as a normal open.

If the read-only open fails because a write-ahead log from an interrupted run
is waiting, the index check is a warning that names the pending state and
suggests `idxr index`; doctor does not recover or checkpoint it. The existing
`Open` is unchanged for the writing path.

`QuickCheck` runs `PRAGMA quick_check` and returns the first line when the
result is not `ok`.

### The disk probe

`statfs` on the nearest existing ancestor of the cache directory, with a
build-tagged no-op on platforms that do not have it. The thresholds are
constants: 1 MiB is the minimum to write at all, 256 MiB is the recommended
minimum for an index rebuild. The numbers are in the design and the detail
says the free space; the spec only says what is a warning and what is a
failure.

### Backends

- The local service probe lists models once, with a three second timeout. A
  model counts as present when its name matches exactly; `llm.ModelInfo`
  already separates chat and embedding capability.
- A configured local chat model that is absent is a failure, because answers
  cannot be written. A missing embedding model while hybrid search is
  configured is a warning, because keyword search still works.
- The remote endpoint is checked with `Remote.Check`, which asks for the model
  list. It sends no note text and no question. A missing key from both the
  keyring and the environment is a failure, and the detail names the source
  the key came from when one is found.
- `search.VectorState` turns a changed embedding model or a stale index into a
  warning that names `idxr index`.

### Output and exit status

Text, on standard output:

```text
ok    runtime        idxr 1.2.0, go1.26.11, linux/amd64
ok    configuration  /home/you/.config/idxr/config.json
ok    folder         /home/you/notes, 42 supported files
warn  pdftotext      not installed; PDF files will be reported as unreadable
ok    index          /home/you/.cache/idxr/.../index.sqlite, 42 files, 318 passages
ok    disk           8.2 GiB free
fail  chat model     llama3.2 is not offered by the local service
      hint           ollama pull llama3.2
```

The summary line counts the statuses. Exit 0 when no check fails, 1 when one
does, 2 on a usage error, and 128 plus the signal number when interrupted.

The JSON document follows the family used by `index` and `ask`:

```json
{"version":1,"command":"doctor","ok":false,
 "checks":[{"name":"chat model","status":"fail","detail":"...","hint":"ollama pull llama3.2"}],
 "error":"1 check failed"}
```

`error` is empty exactly when the status is 0. A usage error with `--json`
still writes a document when `--json` can be found among the arguments, as the
other commands do.

### Timeouts and interruption

Each probe that can block takes the shorter of the caller's context and a
three second timeout. The command builds its context from SIGINT and SIGTERM,
as `index` and `ask` do. On interruption the checks finished so far are
reported, and the status is 130 or 143.

### Flags

`doctor` takes `--json` and `--folder`. There is no `--quiet`: the command has
no progress to suppress. Help is written to standard error, as the other
commands do.

## Risks / Trade-offs

- Read-only SQLite can fail on a database with a waiting write-ahead log. The
  check then warns instead of silently recovering, which is the intended
  trade: doctor must not change anything.
- A model-list request to a remote endpoint is network traffic. It carries no
  corpus text, and the remote check is part of what "can this machine answer"
  means.
- Disk thresholds are guesses: 1 MiB and 256 MiB. They are constants in one
  place and easy to change.
- The probe set can grow into a second implementation. The report is one pass
  over the same helpers the commands use, and a check must not duplicate a
  command's logic when a helper already exists.

## Migration Plan

None. The command is new and reads existing files. Rolling back removes it.

## Open Questions

None that change this design. A repair mode (`--fix`) and a check of answer
quality are deliberately left out.
