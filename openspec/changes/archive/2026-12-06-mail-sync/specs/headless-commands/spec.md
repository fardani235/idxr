# Spec Delta

## MODIFIED Requirements

### Requirement: Standard output stays machine-readable

Progress, warnings, and error text SHALL be written to standard error. Standard
output SHALL carry only the answer and its citations, the index summary, the
mail summary, or the JSON document.

#### Scenario: Progress goes to standard error

- **WHEN** indexing or a mail sync reports progress
- **THEN** the lines appear on standard error and standard output is empty in
  JSON mode, or holds the summary in text mode

## ADDED Requirements

### Requirement: The mail command

The tool SHALL run `idxr mail setup`, `idxr mail sync`, and `idxr mail status`
without a terminal. `mail sync` SHALL write one summary to standard output and
progress to standard error; `--quiet` SHALL silence progress. Without a
terminal, `mail setup` SHALL read the password from `IDXR_MAIL_PASSWORD`.

#### Scenario: A sync summary

- **WHEN** `idxr mail sync` finishes
- **THEN** standard output holds the counts and the folder, and standard error
  holds the progress lines

#### Scenario: Quiet

- **WHEN** `idxr mail sync --quiet` runs
- **THEN** standard error holds no progress lines, and the summary is still
  written

#### Scenario: Setup without a terminal

- **WHEN** `idxr mail setup` runs with no terminal and `IDXR_MAIL_PASSWORD` is set
- **THEN** it completes without drawing a screen

#### Scenario: A usage error

- **WHEN** an unknown subcommand or an unknown flag is given to `idxr mail`
- **THEN** the status is 2

### Requirement: The mail document

With `--json`, `mail sync` SHALL write one document with `version`, `command`,
`action`, `ok`, `address`, `folder`, `fetched`, `skipped`, `removed`, `failed`,
`bound`, `dry_run`, `problems`, and `error`. `mail status` SHALL write one with
`version`, `command`, `action`, `ok`, `address`, `folder`, `last_sync`,
`last_error`, `messages`, `problems`, and `error`. `mail setup` SHALL write one
with `version`, `command`, `action`, `ok`, `address`, `folder`, `problems`, and
`error`.

#### Scenario: The sync document

- **WHEN** `idxr mail sync --json` runs
- **THEN** standard output holds one document with the counts, the bound, and
  the folder, and nothing else

#### Scenario: The status document

- **WHEN** `idxr mail status --json` runs
- **THEN** standard output holds one document with the last sync, the last
  error, and the message count

#### Scenario: The setup document

- **WHEN** `idxr mail setup --json` runs
- **THEN** standard output holds one document with the address and folder

### Requirement: The mail flags

`mail sync` SHALL support `--dry-run`, which reports what would change without
writing; `--since DATE`, which bounds the messages fetched; `--all`, which
clears that bound and fetches older mail; and `--yes`, which skips the
large-sync question. `mail sync` SHALL NOT take the `--folder` flag; its
output folder is `mail.folder`.

#### Scenario: A dry run

- **WHEN** `idxr mail sync --dry-run` runs
- **THEN** it reports the messages it would fetch and remove, and the mail
  folder is unchanged

#### Scenario: The bound is lifted

- **WHEN** `idxr mail sync --all` runs after a `--since` run
- **THEN** the older messages that were not written are fetched

#### Scenario: No folder flag

- **WHEN** `idxr mail sync --folder X` runs
- **THEN** the status is 2

### Requirement: Mail exit status

For `mail`, the tool SHALL exit 0 on success, on nothing new, and when a
large-sync question is declined; 1 on an authentication, network, disk, or
state failure, or when the account is not configured; 2 on a usage error or a
large sync without a terminal and without `--yes`; and 128 plus the signal
number when interrupted, 130 for SIGINT.

#### Scenario: Nothing new

- **WHEN** a sync finds no message to fetch or remove
- **THEN** the status is 0

#### Scenario: The question is declined

- **WHEN** the user declines the large-sync question
- **THEN** nothing is fetched, and the status is 0

#### Scenario: A large sync without a terminal

- **WHEN** the sync would fetch more than 20,000 messages, there is no terminal,
  and `--yes` is not given
- **THEN** the run refuses, fetches nothing, and the status is 2

#### Scenario: Authentication fails

- **WHEN** the server rejects the app password
- **THEN** the status is 1, and the message names the app password

#### Scenario: Not configured

- **WHEN** `idxr mail sync` runs with no mail address configured
- **THEN** the status is 1, and the message names `idxr mail setup`

#### Scenario: Interrupted

- **WHEN** SIGINT arrives during a sync
- **THEN** the run stops and the status is 130

### Requirement: Mail status

`idxr mail status` SHALL report the configured address, the mail folder, the
time of the last successful sync, the last error, and the number of messages
written. With `--json` it SHALL write the status document.

#### Scenario: The last sync is shown

- **WHEN** a sync has run
- **THEN** the status names the address, the folder, the last sync time, and
  the message count

#### Scenario: The last error is shown

- **WHEN** the last run failed after an earlier success
- **THEN** the status shows the earlier sync time and the later error

#### Scenario: No sync has run

- **WHEN** the address is configured and no sync has run
- **THEN** the status says so, and the exit status is 0

#### Scenario: Not configured

- **WHEN** no mail address is configured
- **THEN** the status is 1, and the message names `idxr mail setup`
