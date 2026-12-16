# Spec Delta

## MODIFIED Requirements

### Requirement: Non-interactive entry points

The tool SHALL run `index`, `ask`, `sessions`, `web`, `google`, `db`,
`contents`, `watch`, and `cache` without a terminal and SHALL keep the current
interactive behavior when none is named. The commands SHALL read the same
configuration file as the interactive interface and SHALL NOT modify it, except
`cache`, which uses the cache directory and needs no configuration, `google
setup`, which writes the client ID and account, and `db setup`, which writes
the database connection.

#### Scenario: Commands run without a terminal

- **WHEN** `index`, `ask`, `sessions`, `web`, `google`, `db`, `contents`,
  `watch`, or `cache` runs with no terminal attached
- **THEN** it runs without drawing a screen, except `google setup`, which exits
  2 and asks for a terminal

#### Scenario: Database setup without a terminal

- **WHEN** `db setup` runs with no terminal, the connection values given by
  flags or variables, and `IDXR_DB_PASSWORD` set
- **THEN** it verifies the connection, writes the settings, and exits without
  drawing a screen

#### Scenario: The cache command without a configuration

- **WHEN** `cache list` runs with no configuration file
- **THEN** it reports the cache entries and exits 0

#### Scenario: The interactive default is unchanged

- **WHEN** the tool starts with no subcommand
- **THEN** the interactive interface opens as before, including the folder
  argument and `--setup`

### Requirement: Machine-readable output

With `--json`, each command except `watch` SHALL write exactly one JSON document
to standard output; `watch` SHALL write one JSON object per line for its events.
Each SHALL carry `version` 1 and `command`. An `index` document SHALL carry the
folder, counts, problems, warning, and cancelled flag. An `ask` document SHALL
carry the question, outcome, search mode, answer, citations with location,
warnings, and model. A failure SHALL still produce a document with `error` set
and a non-zero status.

#### Scenario: Index document

- **WHEN** `index --json` completes
- **THEN** standard output holds one document with the counts and an empty
  `error` field

#### Scenario: Ask document carries citations

- **WHEN** `ask --json` answers
- **THEN** each citation carries the path, the locator, the heading, and the
  passage text

#### Scenario: Watch event stream

- **WHEN** `watch --json` emits ready, run, error, or stopped events
- **THEN** standard output holds one JSON object per event instead of one
  document, each carrying `version` 1 and `command`

#### Scenario: Failure is still a document

- **WHEN** a command fails and `--json` is given
- **THEN** the document or watch event carries `error` and the status is
  non-zero

#### Scenario: Success has an empty error field

- **WHEN** a command succeeds
- **THEN** `error` is empty

#### Scenario: Failure names the cause

- **WHEN** the status is not 0
- **THEN** `error` names the cause

### Requirement: Standard output stays machine-readable

Progress, warnings, and error text SHALL be written to standard error. Standard
output SHALL carry only the answer and its citations, the index summary, the
mail summary, the sessions list or record, the web summary or status, the google
summary or status, the db summary or status, the contents tree or document, the
cache summary or document, the watch event stream, or the JSON document.

#### Scenario: Progress goes to standard error

- **WHEN** indexing, a mail sync, a web sync, a google sync, a db sync, or a
  watch run reports progress
- **THEN** the lines appear on standard error; standard output is empty for a
  JSON-mode command except `watch`'s JSON event lines and for `watch` in text
  mode, and holds the summary in text mode for the other commands

#### Scenario: The contents tree is the answer

- **WHEN** `idxr contents` runs in text mode
- **THEN** standard output holds the tree and standard error holds nothing but
  a warning or an error

#### Scenario: The watch events are the output

- **WHEN** `idxr watch --json` reports a ready, run, or stopped event
- **THEN** standard output holds one JSON object per line and standard error
  holds only diagnostics
