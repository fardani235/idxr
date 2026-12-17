# diagnostics Specification

## Purpose

Reports whether this machine can index and answer, check by check, so a
failure is explained in one command instead of one error at a time.

## Requirements

### Requirement: Doctor command

The tool SHALL run a `doctor` command that reports on the machine without a
terminal and without requiring a configuration. It SHALL NOT create or change
the index, the configuration, or any file in the indexed folder.

#### Scenario: No configuration

- **WHEN** doctor runs on a machine with no configuration
- **THEN** it reports the missing configuration, still runs the checks that do
  not need one, and exits 1

#### Scenario: Read-only

- **WHEN** doctor runs on an indexed folder
- **THEN** the index file and every file in the folder are unchanged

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

### Requirement: A remote model list is compared

When a remote endpoint answers with its model list, the tool SHALL compare the
configured chat and embedding model names with it. A name that the list does
not hold SHALL be a warning, not a failure, because a gateway may accept a
name it does not list. An endpoint that lists no models SHALL be a warning
that the name was not verified.

#### Scenario: The name is listed

- **WHEN** the endpoint's list holds the configured name
- **THEN** the check is `ok` and its detail says the name is listed

#### Scenario: The name is not listed

- **WHEN** the endpoint's list holds other names but not the configured one
- **THEN** the check is `warn` with the number of names listed, and the exit
  status is 0

#### Scenario: The list is empty

- **WHEN** the endpoint answers but lists no models
- **THEN** the check is `warn` that the name was not verified

### Requirement: Exit status

Doctor SHALL exit 0 when no check fails, 1 when at least one check fails, 2 on
a usage error, and 128 plus the signal number when interrupted. A warning
SHALL NOT change the exit status.

#### Scenario: One failure

- **WHEN** one check fails and the rest are ok or warn
- **THEN** the exit status is 1

#### Scenario: Usage error

- **WHEN** an unknown flag is given
- **THEN** the exit status is 2

#### Scenario: Interrupted

- **WHEN** doctor is interrupted while a probe runs
- **THEN** the exit status is 130 for SIGINT or 143 for SIGTERM

### Requirement: Machine-readable report

With `--json`, doctor SHALL write one JSON document to standard output
carrying `version` 1, `command`, `ok`, `error`, and `checks`. Each check SHALL
carry `name`, `status`, `detail`, and `hint`. `error` SHALL be empty exactly
when the exit status is 0.

#### Scenario: A script reads the result

- **WHEN** one check fails and `--json` is given
- **THEN** `ok` is false, the failed check is in `checks` with its detail, and
  `error` is not empty

#### Scenario: Success

- **WHEN** no check fails and `--json` is given
- **THEN** `ok` is true and `error` is empty

### Requirement: Text report and streams

The text report SHALL be written to standard output, one line per check with
its status and detail, followed by a summary. Usage errors and every other
message for a person SHALL go to standard error.

#### Scenario: The report is on standard output

- **WHEN** doctor runs without `--json`
- **THEN** standard output holds the report and standard error holds only
  messages about failures of the command itself

### Requirement: No data is sent

Doctor SHALL NOT send note text, questions, or file names off the machine. A
remote endpoint SHALL be contacted only for its model list, and only when
sending to it was confirmed in the setup screen on this machine for the
folder, because that request carries the API key.

#### Scenario: The remote check

- **WHEN** the remote endpoint is checked
- **THEN** the only request holds no note text, no question, and no file name

#### Scenario: An unconfirmed endpoint

- **WHEN** the configuration names a remote endpoint that was not confirmed in
  the setup screen for the folder
- **THEN** the endpoint is not contacted, the API key is not sent, and the
  check that needs the endpoint is `fail` with a hint that names the setup
  screen

### Requirement: Interruption

An interruption SHALL cancel any running probe, and doctor SHALL exit with 128
plus the signal number. Doctor changes nothing, so there is no state to leave
usable.

#### Scenario: A slow model service

- **WHEN** SIGINT arrives while the model service probe is waiting
- **THEN** the command stops and exits 130

### Requirement: The chat model check names the context window

The chat model check SHALL report the context window the prompt is sized to and
where the number came from: the setting, the local service, the known model
table, or the fallback.

#### Scenario: The window and its source

- **WHEN** `idxr doctor` examines a configured chat model
- **THEN** the chat model check names the context window and its source

### Requirement: The index check names the keyword tokenizer

The index check SHALL name the keyword tokenizer recorded in the index:
`english`, `unicode`, or `trigram`. The detail SHALL be read from the index
and SHALL NOT contact a model. An index that records no tokenizer SHALL be
reported as `english`, which is what such an index was built with. An index
that records a tokenizer that is not one of the three SHALL fail the index
check, with the recorded value shortened and escaped, and the hint SHALL name
the command that rebuilds the keyword index.

#### Scenario: The tokenizer is in the index line

- **WHEN** `idxr doctor` examines an indexed folder
- **THEN** the index check names the tokenizer next to the file and passage
  counts

#### Scenario: A missing record

- **WHEN** an index of this schema records no tokenizer
- **THEN** the index check names `english`

#### Scenario: A recorded tokenizer this build does not know

- **WHEN** the index records a tokenizer that is not `english`, `unicode`, or
  `trigram`
- **THEN** the index check fails, says questions fail until the keyword index
  is rebuilt, and hints `idxr index`

### Requirement: The embedding check names the relevance floor

The embedding check in `idxr doctor` SHALL name, in its detail, the
meaning-based relevance floor in use, the embedding model it belongs to, and
whether it came from the setting, the model table, or the default. An unknown
model SHALL be reported as using the default. The report's fields SHALL not
change.

#### Scenario: The floor and its source

- **WHEN** `idxr doctor` examines an indexed folder whose model has a
  calibrated floor
- **THEN** the embedding check names the floor and the model

#### Scenario: The setting overrides it

- **WHEN** `search.min_cosine` is above zero
- **THEN** the check names that value and says it came from the setting

#### Scenario: An unknown model

- **WHEN** the index records a model this build does not know
- **THEN** the check names the default and says the model is not known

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
