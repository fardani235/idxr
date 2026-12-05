# headless-commands Specification

## Purpose

Runs indexing and questions without a terminal, with output and an exit status
a script can rely on, while keeping the safety rules of the interactive
interface.

## Requirements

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

### Requirement: Question input is bounded and clean

The `ask` command SHALL accept a question of 1 to 2000 characters. Control
characters other than newline and tab, and invisible direction marks, SHALL be
removed before the question is searched for, sent to the model, or written. An
empty question, or one longer than the limit, SHALL be a usage error. Standard
input SHALL be read to at most 64 KiB.

#### Scenario: Empty or too long

- **WHEN** the question is empty, or holds more than 2000 characters
- **THEN** the status is 2 and no question is asked

#### Scenario: Control characters are removed

- **WHEN** the question holds a control character or a direction override
- **THEN** the question that is searched for, sent, and written holds neither

#### Scenario: Standard input is bounded

- **WHEN** standard input holds more than 64 KiB
- **THEN** the status is 2 and no question is asked

### Requirement: A broken stream is a failure

An answer stream that ends with an error after some text SHALL be reported as
a failure with status 1. The partial answer SHALL be written only in the JSON
document; in the text form standard output SHALL stay empty.

#### Scenario: The stream breaks after some text

- **WHEN** the answer stream ends with an error after two sentences
- **THEN** the status is 1, standard output is empty, and the JSON document
  holds the partial answer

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

#### Scenario: Success has an empty error field

- **WHEN** a command succeeds
- **THEN** `error` is empty

#### Scenario: Failure names the cause

- **WHEN** the status is not 0
- **THEN** `error` names the cause

### Requirement: Two runs on one folder do not damage each other

A run that writes the index SHALL be serialised with any other writer, a run
that only reads SHALL NOT wait for a writer, and a rebuild SHALL wait for a
writer before it removes the index. A run that waits SHALL be interruptible.

#### Scenario: Writers overlap

- **WHEN** two index runs start on one folder together
- **THEN** both finish and the final index is consistent

#### Scenario: A reader does not wait

- **WHEN** `ask --no-index` reads while an index run writes
- **THEN** it answers from the index as it was

#### Scenario: A rebuild waits

- **WHEN** a rebuild is needed while an index run writes
- **THEN** it waits for that run and then replaces the index

### Requirement: An error never carries the API key

An error from a backend SHALL NOT contain the configured API key, whether the
error arrives as an HTTP status or inside a streamed event.

#### Scenario: The backend quotes the key

- **WHEN** a backend quotes the Authorization header in an error body or a
  streamed event
- **THEN** the message says the key was removed and never holds the key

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
error, 3 when `ask` finds no passage or no room for one, and 128 plus the
signal number when interrupted. A model failure without answer text SHALL exit
1. A partial answer that was cut off by the size limit SHALL exit 0.

#### Scenario: Usage error

- **WHEN** an unknown flag or an empty question is given
- **THEN** the status is 2

#### Scenario: Nothing found

- **WHEN** the question matches no passage, or no passage fits the model's
  context window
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
usable. A cancelled `index` run SHALL write the cancellation to standard error,
SHALL carry `cancelled` true in its JSON document, and SHALL exit with 128 plus
the signal number.

#### Scenario: Cancelled index is still usable

- **WHEN** `index` receives SIGINT part way through a folder
- **THEN** a later query still answers from the previous index and the status
  is 130

### Requirement: The index document carries the sizes

With `--json`, an `index` document SHALL also carry `index_bytes`,
`vector_bytes`, and `maintained`. The sizes SHALL be measured after the run,
and `maintained` SHALL say whether the analysis and the full-text
optimisation ran.

#### Scenario: The sizes are present

- **WHEN** `index --json` completes
- **THEN** the document holds the index size, the vector size, and the
  maintenance marker

#### Scenario: The sizes are after compaction

- **WHEN** maintenance compacted the database
- **THEN** the reported index size is the size after compaction and
  `maintained` is true

### Requirement: The index document carries the vector index

With `--json`, an `index` document SHALL also carry `vector_index` (the kind
selected for the current index), `vector_index_bytes` (its estimated memory),
and `vector_build_ms` (the build time of the approximate index, zero when none
was built).

#### Scenario: An approximate index was built

- **WHEN** an indexing run builds the approximate index
- **THEN** the document names it, the estimated memory, and the build time

#### Scenario: An exact index needs no build

- **WHEN** the run selects an exact scan
- **THEN** the document names the scan, its estimated memory, and a build time
  of zero

### Requirement: The ask document carries the prompt cost

With `--json`, an `ask` document SHALL also carry `prompt_tokens`,
`context_tokens`, `answer_tokens`, `sources_used`, and `sources_dropped`. The
token counts SHALL be estimates when the model has no local tokenizer.

#### Scenario: The cost is in the document

- **WHEN** `ask --json` answers
- **THEN** the document holds the prompt tokens, the window, the answer
  reserve, and the used and dropped passage counts
