# Spec Delta

## ADDED Requirements

### Requirement: ask can write its answer to a file

`ask --out FILE` SHALL write the answer in the export form after it is
complete, and SHALL still write the answer to standard output, or the JSON
document with `--json`. A question with no answer SHALL write no file and keep
its status. A write failure SHALL leave standard output and the document
intact, carry the error in the document, and exit 1.

#### Scenario: The answer is added to a file

- **WHEN** `ask --out answer.md` answers
- **THEN** the answer is on standard output and the Markdown form is in the
  file

#### Scenario: JSON and a file

- **WHEN** `ask --json --out answer.md` answers
- **THEN** the JSON document is on standard output and the Markdown form is in
  the file

#### Scenario: No answer

- **WHEN** the question ends without an answer
- **THEN** no file is written, and the usual status is returned

#### Scenario: The write fails

- **WHEN** the file cannot be written
- **THEN** the answer is still on standard output, the document carries the
  error, and the status is 1

### Requirement: The output file is checked before the index run

The destination of `--out` SHALL be refused when it lies inside the indexed
folder, and when it exists unless `--force` is given. Both checks SHALL run
after the folder is resolved and before any indexing run or model call. A
destination that is a directory, a device, a pipe, or a path ending in a
separator SHALL be a usage error. `--force` without `--out`, an empty `--out`,
and `--out -` SHALL be usage errors.

#### Scenario: The destination is inside the folder

- **WHEN** `--out` names a path inside the indexed folder
- **THEN** the run is refused before the index run or the model, and the
  message names the folder

#### Scenario: The file exists

- **WHEN** the destination exists and `--force` is not given
- **THEN** the run is refused before the index run or the model, and the
  message says the file exists

#### Scenario: Overwrite

- **WHEN** the destination exists and `--force` is given
- **THEN** the file is replaced after the answer

#### Scenario: A flag without its partner

- **WHEN** `--force` is given without `--out`, or `--out` is empty
- **THEN** the status is 2

#### Scenario: A destination that is not a file

- **WHEN** `--out` names a directory, a device, a pipe, or a path ending in a
  separator
- **THEN** the status is 2 and nothing is written

#### Scenario: Standard output as a path

- **WHEN** `--out` is `-`
- **THEN** the status is 2, because the flag does not write to standard output
