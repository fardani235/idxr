# Spec Delta

## ADDED Requirements

### Requirement: The report shows the last egress entries

The report SHALL show the last five entries of the egress log, oldest first,
each with its time, workspace, endpoint, model, kind, and counts. It SHALL NOT
show the question hash or any text. When the current file holds fewer than
five, the previous file SHALL be read too. A missing or empty log SHALL be
named as such and the check SHALL not fail. A line that cannot be read SHALL be
counted, and the rest SHALL be shown. A log that exists but cannot be opened
SHALL be a warning with the reason.

#### Scenario: Entries are shown

- **WHEN** the log holds entries
- **THEN** the egress check shows the last five, oldest first

#### Scenario: There is no log

- **WHEN** the log does not exist
- **THEN** the egress check says that no request has been recorded and does
  not fail; it does not claim that nothing left the machine, because a log
  that was deleted or could not be written is absent too

#### Scenario: A damaged line

- **WHEN** one line of the log cannot be read
- **THEN** it is counted, the readable entries are shown, and the check does
  not fail

#### Scenario: The previous file is read

- **WHEN** the current file holds fewer than five entries
- **THEN** the entries before them are read from the previous file

#### Scenario: The log cannot be opened

- **WHEN** the log exists and cannot be opened
- **THEN** the check is a warning with the reason and the report still runs

## MODIFIED Requirements

### Requirement: What counts as a failure

A missing configuration, an unreadable folder, a damaged index, a local model
that the service does not offer, a model service that is unreachable while it
writes the answers, a remote endpoint that does not answer, a remote endpoint
without a key, and a remote endpoint that was not confirmed in the setup
screen for the folder SHALL be failures. A missing `pdftotext`, an absent
index, low free disk, a changed embedding model, and an egress log that cannot
be opened SHALL be warnings.

#### Scenario: A configured model is missing

- **WHEN** the configured chat model is not offered by the model service
- **THEN** the chat check is `fail` and the exit status is 1

#### Scenario: Optional parts are missing

- **WHEN** `pdftotext` is missing and the folder was never indexed
- **THEN** both checks are `warn` and the exit status is 0

#### Scenario: Low disk

- **WHEN** free space is below the recommended level but above the minimum
- **THEN** the disk check is `warn`

#### Scenario: An unreadable egress log

- **WHEN** the egress log exists and cannot be opened
- **THEN** the egress check is `warn` with the reason, and the exit status is 0

### Requirement: Report contents

The report SHALL cover the runtime, the configuration, the workspaces, the
folder, `pdftotext`, the index, free disk, the local model service, the chat
model, the embedding model, and the egress log. It SHALL name the workspace it
examined. Each check SHALL carry one status, `ok`, `warn`, `fail`, or `skip`, a
detail, and a hint when an action is needed.

#### Scenario: Everything is present

- **WHEN** every part is present and usable
- **THEN** every check is `ok` or `skip` and the exit status is 0

#### Scenario: pdftotext is missing

- **WHEN** `pdftotext` is not installed
- **THEN** its check is `warn`, the detail says PDF files are unreadable, and
  Markdown is still reported as usable

#### Scenario: The configuration is missing

- **WHEN** a check needs the configuration and there is none
- **THEN** that check is `skip`

#### Scenario: The index is damaged

- **WHEN** the integrity check on the index fails
- **THEN** the index check is `fail` and its detail carries the integrity
  result

#### Scenario: The selected workspace's folder is missing

- **WHEN** the examined workspace's folder does not exist
- **THEN** the folder check is `fail`, names the workspace and the folder, and
  hints at `idxr workspace list`

#### Scenario: Another workspace's folder is missing

- **WHEN** a workspace other than the examined one has a missing folder
- **THEN** that workspace is reported with the status `skip` and its folder is
  named

#### Scenario: There is no workspace

- **WHEN** the configuration holds no workspace and none is selected
- **THEN** the folder check is `fail`, names the setup screen, and the status
  is 1
