# Spec Delta

## MODIFIED Requirements

### Requirement: Non-interactive entry points

The tool SHALL run `index`, `ask`, `related`, `sessions`, `web`, `google`, `db`,
`contents`, `watch`, and `cache` without a terminal and SHALL keep the current
interactive behavior when none is named. The commands SHALL read the same
configuration file as the interactive interface and SHALL NOT modify it, except
`cache`, which uses the cache directory and needs no configuration, `google
setup`, which writes the client ID and account, and `db setup`, which writes
the database connection.

#### Scenario: Commands run without a terminal

- **WHEN** `index`, `ask`, `related`, `sessions`, `web`, `google`, `db`,
  `contents`, `watch`, or `cache` runs with no terminal attached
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

### Requirement: Safety rules in non-interactive use

Non-interactive runs SHALL apply the folder rules and SHALL NOT write inside
the indexed folder, except for the managed source folders of a source command
and the hidden files they own, and except `cache`, which names an index and
whose folder may be gone. A run SHALL refuse a configuration whose data-egress
choices were not confirmed on this machine, naming the setup screen in the
message, except a command that sends no note to a model: a source command,
`contents`, or `related`.

#### Scenario: Unconfirmed remote endpoint

- **WHEN** a run that is not a source, contents, or related command uses a
  configuration that sends data off the machine and that choice was not
  confirmed here
- **THEN** the run refuses and exits 1

#### Scenario: Folder contains the cache

- **WHEN** the folder contains idxr's cache or configuration directory
- **THEN** the command refuses and names the folder

#### Scenario: A source command with an unconfirmed model

- **WHEN** `web sync`, `google sync`, or `db sync` runs on a workspace whose
  remote model was never confirmed
- **THEN** it runs, because the source sends no note to a model

#### Scenario: A contents run with an unconfirmed model

- **WHEN** `idxr contents` runs on a workspace whose remote model was never
  confirmed
- **THEN** it runs and sends nothing, because it opens no model

#### Scenario: A related run with an unconfirmed model

- **WHEN** `idxr related` runs on a workspace whose remote model was never
  confirmed
- **THEN** it runs and sends nothing, because it opens no model

#### Scenario: A source writes its folder

- **WHEN** a source command writes a page, a document, or a database description
- **THEN** the only change in the indexed folder is its managed source folder
  and the hidden files it owns

#### Scenario: The cache names a missing folder

- **WHEN** `cache remove` names a folder that no longer exists
- **THEN** it runs, because it names an index and not a corpus

### Requirement: Standard output stays machine-readable

Progress, warnings, and error text SHALL be written to standard error. Standard
output SHALL carry only the answer and its citations, the index summary, the
mail summary, the sessions list or record, the web summary or status, the
google summary or status, the db summary or status, the contents tree or
document, the related rows or document, the cache summary or document, the
watch event stream, or the JSON document.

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

#### Scenario: The related result is the output

- **WHEN** `idxr related` runs in text mode or with `--json`
- **THEN** standard output holds only the related rows or the related document,
  and notices and errors go to standard error

#### Scenario: The watch events are the output

- **WHEN** `idxr watch --json` reports a ready, run, or stopped event
- **THEN** standard output holds one JSON object per line and standard error
  holds only diagnostics
