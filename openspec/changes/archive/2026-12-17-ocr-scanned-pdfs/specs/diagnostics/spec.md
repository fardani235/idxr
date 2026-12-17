# Spec Delta

## MODIFIED Requirements

### Requirement: Report contents

The report SHALL cover the runtime, the configuration, the workspaces, the
folder, `pdftotext`, `ocr`, the index, free disk, the local model service, the
chat model, the embedding model, and the egress log. It SHALL name the
workspace it examined. Each check SHALL carry one status, `ok`, `warn`, `fail`,
or `skip`, a detail, and a hint when an action is needed.

#### Scenario: Everything is present

- **WHEN** every part is present and usable
- **THEN** every check is `ok` or `skip` and the exit status is 0

#### Scenario: pdftotext is missing

- **WHEN** `pdftotext` is not installed
- **THEN** its check is `warn`, the detail says PDF files are unreadable, and
  Markdown is still reported as usable

#### Scenario: The OCR tools are missing

- **WHEN** `tesseract` or `pdftoppm` is not installed
- **THEN** the `ocr` check is `warn`, its detail names the missing binary, and
  scanned PDF pages are described as not OCRed

#### Scenario: The OCR tools are present

- **WHEN** `tesseract` and `pdftoppm` are installed
- **THEN** the `ocr` check is `ok` and names their versions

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

#### Scenario: OCR tools are missing

- **WHEN** `tesseract` or `pdftoppm` is missing
- **THEN** the `ocr` check is `warn` and the exit status is 0

#### Scenario: Low disk

- **WHEN** free space is below the recommended level but above the minimum
- **THEN** the disk check is `warn`

#### Scenario: An unreadable egress log

- **WHEN** the egress log exists and cannot be opened
- **THEN** the egress check is `warn` with the reason, and the exit status is 0
