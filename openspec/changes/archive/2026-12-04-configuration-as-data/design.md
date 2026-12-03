# Design

## Context

See `proposal.md` for motivation. Today:

- `internal/config/config.go` holds the `Config` struct with no version,
  `Default()`, `Normalize()`, `Load` and `Save`. `Load` reads the raw JSON,
  unmarshals it into the struct, and normalizes; keys it does not know are
  dropped from memory. `Save` normalizes, merges the new values over the
  existing raw file at every level, and writes atomically with mode 0600, so
  unknown keys survive a rewrite.
- The setup screen builds a `Config` from `Default()` and calls `Save`. It is
  the only writer.
- `internal/session.Open` loads the file when the caller does not pass a
  `Config` (the non-interactive commands), and takes the terminal's already
  saved `Config` otherwise. The doctor loads the file itself.
- The egress confirmation lives in the index, not the configuration. A remote
  configuration is refused until the setup screen records the confirmation
  for the folder.
- Only `--folder` reaches the configuration today, as a command argument.

## Goals / Non-Goals

**Goals:**

- A versioned file that migrates on read and refuses a newer one.
- One definition of the effective settings, used by the config command and
  the non-interactive commands.
- A command to show, validate, and write the file without a terminal.
- No weakening of the egress rule.

**Non-Goals:**

- Storing or reading the API key. It stays in the keyring or `IDXR_API_KEY`.
- A keyring-management command, or a network probe in validation.
- The terminal applying the environment overlay; the setup screen keeps
  showing and saving the file.
- Changing the index, the chunking, or the egress rule.

## Decisions

### A version field with migrations on the raw map

```go
const CurrentVersion = 1

type Config struct {
	Version int `json:"version"`
	// ...the existing fields
}

// migration moves the raw document from version i to i+1.
type migration func(raw map[string]any) error

var migrations = []migration{migrate0to1}
```

`Load` reads the raw document with `json.Decoder.UseNumber`, reads
`raw["version"]` (absent is 0), and:

- refuses a version above `CurrentVersion` with a `*NewerConfigError` naming
  both versions;
- applies the migration steps from the recorded version to the current one
  on the raw document, then sets `raw["version"]` to the current version;
- unmarshals the migrated document into `Config` and normalizes it.

A version that is not a whole number is refused as malformed. The first
migration, 0 to 1, stamps the version; a configuration that predates the
version field needs nothing else, because `Normalize` already filled every
field.

Migrations work on the raw map, not on an old struct, so a future field
rename can read the old key and write the new one without losing the keys
this build does not know.

`Save` writes the current version (it is part of the struct) and keeps its
existing merge of unknown keys. `Load` never writes; an old file is migrated
in memory each time until a command saves it.

An older build reads a file with `version` as an unknown key, ignores it, and
`Save` merges it back, so the file stays usable in both directions.

### Effective settings: defaults, file, environment, flags

```go
type Overrides struct {
	Folder, Chat, LocalModel, RemoteModel, LocalURL, RemoteURL     *string
	Search, EmbeddingBackend, EmbeddingModel, RemoteEmbeddingModel *string
}

func Apply(cfg Config, getenv func(string) string, o Overrides) Config
```

The environment variables are:

| Variable | Field |
|---|---|
| `IDXR_FOLDER` | `folder` |
| `IDXR_CHAT` | `chat.backend` (`none`, `local`, `remote`) |
| `IDXR_LOCAL_MODEL` | `chat.local_model` |
| `IDXR_REMOTE_MODEL` | `chat.remote_model` |
| `IDXR_LOCAL_URL` | `local.url` |
| `IDXR_REMOTE_URL` | `remote.url` |
| `IDXR_SEARCH` | `search.mode` (`keyword`, `hybrid`) |
| `IDXR_EMBED_BACKEND` | `search.embedding_backend` (`local`, `remote`) |
| `IDXR_EMBED_MODEL` | `search.embedding_model` |
| `IDXR_REMOTE_EMBED_MODEL` | `search.remote_embedding_model` |

An empty variable is unset. Flags use the same names with a leading `--` and
override the environment. The result is normalized again, so a bad value is
reported rather than used.

Where the overlay applies:

- `session.Open` when it loads the file itself, which is the
  non-interactive path. A `--folder` argument still overrides everything.
- The doctor, which loads the file itself.
- The `config` command, for showing, validating, and writing.

The terminal passes the `Config` it loaded or saved, so the setup screen and
the chat are never changed by the environment. This is deliberate: a stray
`IDXR_CHAT` must not silently change what the screen shows.

### The config command

```text
idxr config [flags]          show and validate the effective settings
idxr config set [flags]      write them over the current file
```

`config` prints, for a person:

```text
configuration  /home/you/.config/idxr/config.json, version 1
folder         /home/you/notes
chat           none
search         keyword
local          http://localhost:11434
remote         https://api.openai.com/v1
credential     keyring idxr, account api-key, env IDXR_API_KEY
ok
```

The settings go to standard output; problems go to standard error, one line
each. Exit 0 when there are none, 1 when there are, 2 on a usage error, and
128 plus the signal number when interrupted (the folder check is local and
quick, but the rule is the same everywhere).

With `--json`, one document on standard output:

```json
{"version":1,"command":"config","ok":true,
 "config":{"version":1,"folder":"/home/you/notes","chat":{"backend":"none"},"...":"..."},
 "problems":[],"error":""}
```

The document's `version` is the family version used by `index` and `ask`; the
configuration's own version is `config.version`.

### Validation

A configuration is usable when:

- `Normalize` accepts it: known backends, a valid local and remote URL, valid
  model and credential names, and valid chunk settings;
- the folder is not empty and `session.CheckFolder` accepts it: it exists, it
  is a folder, and it does not hold the cache or configuration directory.

Validation reads no keyring, makes no request, and writes nothing. The
credential references are printed, not resolved. A remote configuration with
no key is therefore *usable* here; the doctor and the first run report the
missing key.

### Writing with `config set`

`config set` starts from the current file, or the defaults when there is none,
applies the environment and the flags, normalizes, and validates the folder.
When validation fails it prints the problems and exits 1 without opening the
file for writing. Otherwise it calls `config.Save`, which is atomic, uses
0600, records the version, and keeps unknown keys.

A remote configuration is written as asked, with a warning that the setup
screen must confirm the folder before anything is sent. The command does not
record the confirmation: that record lives in the index and is the setup
screen's to write. The egress rule is unchanged.

### The setup screen

The setup screen already builds from `Default()`, which now carries
`Version: CurrentVersion`; its save records the version with no other change.
The first-run and setup text stays as it is.

## Risks / Trade-offs

- The environment overlay changes what a command sees when `IDXR_*` variables
  are set. The names are specific, the README and help list them, and the
  terminal is deliberately exempt.
- `config` without a file shows the defaults, which have no folder, and exits
  1 with that problem. That is honest: the tool is not configured yet.
- Validation without the keyring says a remote configuration is usable even
  when no key is present. The doctor remains the place that checks the key.
- The flag list is long. It mirrors the file, and `--help` groups it.

## Migration Plan

Existing files (version 0) are migrated on read; the next save writes
version 1. An older build ignores the version key and preserves it through
its unknown-key merge. No setting is renamed or removed.

## Decisions made during implementation

These were open when the work started. Each was decided, and is recorded
here in place of a question.

- **`Apply` returns an error.** The signature above returns only a `Config`,
  but the result "is normalized again, so a bad value is reported rather than
  used". `Apply` is `func Apply(cfg, getenv, overrides) (Config, error)`. With
  an error it still returns the settings as they were laid over, for `config`
  to show; they are not used. The error names the variable or flag that set
  the rejected value. `Sources` lists what is laid over, for the `overrides`
  line of `config` and the detail of the doctor's configuration check.
- **`Save` refuses a newer file as well as `Load`.** The spec says a newer
  file is refused and nothing is written. Every caller loads first, but the
  merge in `Save` would stamp a newer file with this build's version, so the
  rule is enforced in `Save` too.
- **A file that is the JSON `null`** is read as an empty document, as before
  the version. Found by fuzzing: the migration wrote into a nil map.
- **A version that does not fit an integer** is refused as malformed, not as
  newer.
- **`Normalize` owns the in-memory version.** 0 becomes the current version;
  any other value than the current one is rejected.
- **The environment does not replace the file.** `index` and `ask` still
  stop with no file when `IDXR_` variables are set. The no-configuration
  message names `idxr config set`.
- **Empty values.** A variable that is empty or white space is unset, and
  values are trimmed. An empty flag is a usage error (most often an unset
  variable in a script), except for the four model flags, where it clears
  the model.
- **The folder is written resolved**: absolute, with symbolic links resolved,
  as the setup screen writes it. `config` shows it the same way.
- **The remote address is always checked by `config`.** `Normalize` checks it
  only when a backend uses it. The design lists "a valid local and remote
  URL", so `config` and `config set` check an unused address too, and a bad
  one is found when it is written. That check also names the variable or flag
  that set the address, like the checks inside `Apply`.
- **A file that cannot be read** (not valid, newer, not a regular file) ends
  `config` and `config set` with status 1, nothing on standard output in the
  text form, and `"config": null` in the document. Nothing is laid over an
  unknown file and it is not replaced.
- **The document has three more keys**: `path`, `written`, and `warning`.
  `command` is `config` or `config set`. `error` is empty exactly when the
  status is 0; with problems it is their count.
- **The last line of the text form** is `ok`, `not usable`, `written`, or
  `not written`. An `overrides` line appears when a variable or flag is in
  effect. With no file the first line ends in `no file yet`. The first line
  shows the version the file records; a file that was migrated in memory is
  shown as `version 0, read as 1`, and a successful `config set` shows the
  version it wrote.
- **The remote warning is always given** when the written configuration
  sends data out. `config set` does not open the index to see whether that
  identity was confirmed before; the sentence is true in both cases.
- **Unknown keys are kept and never printed.** The document holds the known
  settings only.
- **The doctor's hints.** When a variable names the folder or causes the
  failure, the hint names the variable and not the setup screen, which does
  not read it.
- **`config` is a command name**, so a folder named `config` is given to the
  terminal chat as `./config`, like `./index`, `./ask`, and `./doctor`.
- **Egress and the overlay.** No code was added to the egress rule. The
  overlay is applied before `session.Open` decides it, and the confirmed
  identity names the address and what is sent, so a variable or `config set`
  that adds a remote backend, changes the address, sends more, or names
  another folder is refused. Tests hold this for `index`, `ask`, and
  `doctor`, with a count of the requests that reached the endpoint.

## Open Questions

None that change this design. A keyring-management command and an interactive
`config` editor are deliberately left out.
