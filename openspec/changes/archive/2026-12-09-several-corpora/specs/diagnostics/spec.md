# Spec Delta

## MODIFIED Requirements

### Requirement: Report contents

The report SHALL cover the runtime, the configuration, the workspaces, the
folder, `pdftotext`, the index, free disk, the local model service, the chat
model, and the embedding model. It SHALL name the workspace it examined. Each
check SHALL carry one status, `ok`, `warn`, `fail`, or `skip`, a detail, and a
hint when an action is needed.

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
