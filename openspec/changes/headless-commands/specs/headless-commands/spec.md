# Spec Delta

## Purpose

Runs indexing and questions without a terminal, with output and an exit status
a script can rely on, while keeping the safety rules of the interactive
interface.

## ADDED Requirements

### Requirement: Non-interactive entry points

The tool SHALL run `index` and `ask` without a terminal and SHALL keep the
current interactive behavior when neither is named. Both commands SHALL read
the same configuration file as the interactive interface and SHALL NOT modify
it.

#### Scenario: Commands run without a terminal

- **WHEN** `index` or `ask` runs with no terminal attached
- **THEN** it completes without drawing a screen

#### Scenario: The interactive default is unchanged

- **WHEN** the tool starts with no subcommand
- **THEN** the interactive interface opens as before, including the folder
  argument and `--setup`

### Requirement: Index command

The `index` command SHALL update the index for the configured folder, or for
the folder named by `--folder` or as its only argument. It SHALL print a
summary with the file count, the passage count, the files read, unchanged, and
removed, and the problem count. It SHALL list each file with a problem on
standard error with its reason, and SHALL still exit 0 when the run completes.

#### Scenario: Summary and problems

- **WHEN** a folder holds two notes and one PDF without a text layer
- **THEN** the summary reports the two notes, lists the PDF with its reason on
  standard error, and the status is 0

#### Scenario: Second run is incremental

- **WHEN** the command runs twice with no file change between the runs
- **THEN** the second summary reports both files as unchanged

#### Scenario: Folder override is not saved

- **WHEN** `--folder` names another folder
- **THEN** that folder is indexed and the configuration file is unchanged

### Requirement: Ask command

The `ask` command SHALL answer one question. The question SHALL be its
argument, or standard input when the argument is absent; when standard input is
a terminal and no argument is given, the command SHALL fail as a usage error.
It SHALL retrieve passages, use the configured chat model, and print the answer
followed by a numbered citation list.

#### Scenario: Answer with a citation

- **WHEN** a question is given and the model answers with one citation
- **THEN** the answer and one numbered citation are printed

#### Scenario: Question from a pipe

- **WHEN** the question is written to standard input and no argument is given
- **THEN** that text is used as the question

#### Scenario: No chat model

- **WHEN** no chat model is configured
- **THEN** the command exits 1 with a message that names the setup screen

### Requirement: Ask uses a current index

By default `ask` SHALL bring the index up to date before it retrieves, with
progress on standard error. With `--no-index` it SHALL use the index as it is,
and SHALL fail when no index exists for the folder.

#### Scenario: Missing index without --no-index

- **WHEN** the folder was never indexed and `ask` runs without `--no-index`
- **THEN** the folder is indexed first and the question is answered

#### Scenario: Missing index with --no-index

- **WHEN** the folder was never indexed and `--no-index` is given
- **THEN** the command exits 1 and says that no index exists

### Requirement: Machine-readable output

With `--json`, each command SHALL write exactly one JSON document to standard
output. The document SHALL carry `version` 1 and `command`. An `index` document
SHALL carry the folder, the counts, the problems, the warning, and the
cancelled flag. An `ask` document SHALL carry the question, the outcome, the
search mode, the answer, the citations with their location, the warnings, and
the model. A failure SHALL still produce a document with `error` set and a
non-zero status.

#### Scenario: Index document

- **WHEN** `index --json` completes
- **THEN** standard output holds one document with the counts and an empty
  `error` field

#### Scenario: Ask document carries citations

- **WHEN** `ask --json` answers
- **THEN** each citation carries the path, the locator, the heading, and the
  passage text

#### Scenario: Failure is still a document

- **WHEN** a command fails and `--json` is given
- **THEN** the document carries `error` and the status is non-zero

### Requirement: Standard output stays machine-readable

Progress, warnings, and error text SHALL be written to standard error. Standard
output SHALL carry only the answer and its citations, the index summary, or the
JSON document.

#### Scenario: Progress goes to standard error

- **WHEN** indexing reports progress
- **THEN** the lines appear on standard error and standard output is empty in
  JSON mode, or holds the summary in text mode

### Requirement: Exit status

The commands SHALL exit 0 on success, 1 on a runtime failure, 2 on a usage
error, 3 when `ask` finds no passage, and 128 plus the signal number when
interrupted. A model failure without answer text SHALL exit 1. A partial answer
that was cut off by the size limit SHALL exit 0.

#### Scenario: Usage error

- **WHEN** an unknown flag or an empty question is given
- **THEN** the status is 2

#### Scenario: Nothing found

- **WHEN** the question matches no passage
- **THEN** the status is 3 and standard output is empty

#### Scenario: Interrupted

- **WHEN** indexing is interrupted with SIGINT
- **THEN** the status is 130

### Requirement: Safety rules in non-interactive use

Non-interactive runs SHALL apply the folder rules, SHALL NOT write inside the
indexed folder, and SHALL refuse a configuration whose data-egress choices were
not confirmed on this machine, naming the setup screen in the message.

#### Scenario: Unconfirmed remote endpoint

- **WHEN** the configuration sends data off the machine and that choice was not
  confirmed here
- **THEN** both commands refuse and exit 1

#### Scenario: Folder contains the cache

- **WHEN** the folder contains idxr's cache or configuration directory
- **THEN** the command refuses and names the folder

### Requirement: Interruption

An interruption SHALL cancel the work in progress and leave the previous index
usable. A cancelled `index` run SHALL report `cancelled` in its summary and in
its JSON document, and the status SHALL be 128 plus the signal number.

#### Scenario: Cancelled index is still usable

- **WHEN** `index` receives SIGINT part way through a folder
- **THEN** a later query still answers from the previous index and the status
  is 130
