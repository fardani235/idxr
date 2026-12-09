# Spec Delta

## MODIFIED Requirements

### Requirement: Non-interactive entry points

The tool SHALL run `index`, `ask`, and `sessions` without a terminal and SHALL
keep the current interactive behavior when none is named. The commands SHALL
read the same configuration file as the interactive interface and SHALL NOT
modify it.

#### Scenario: Commands run without a terminal

- **WHEN** `index`, `ask`, or `sessions` runs with no terminal attached
- **THEN** it completes without drawing a screen

#### Scenario: The interactive default is unchanged

- **WHEN** the tool starts with no subcommand
- **THEN** the interactive interface opens as before, including the folder
  argument and `--setup`

### Requirement: Ask command

The `ask` command SHALL answer one question. The question SHALL be its
argument, or standard input when the argument is absent; when standard input is
a terminal and no argument is given, the command SHALL fail as a usage error.
It SHALL retrieve passages, use the configured chat model, and print the answer
followed by a numbered citation list. With `--session <id>` it SHALL continue that
stored conversation and save the exchange; without it, it SHALL write nothing to
the session store.

#### Scenario: Answer with a citation

- **WHEN** a question is given and the model answers with one citation
- **THEN** the answer and one numbered citation are printed

#### Scenario: Question from a pipe

- **WHEN** the question is written to standard input and no argument is given
- **THEN** that text is used as the question

#### Scenario: No chat model

- **WHEN** no chat model is configured
- **THEN** the command exits 1 with a message that names the setup screen

#### Scenario: A session is continued

- **WHEN** `--session` names a stored conversation
- **THEN** the answer uses its exchanges and the new exchange is appended to it

### Requirement: Standard output stays machine-readable

Progress, warnings, and error text SHALL be written to standard error. Standard
output SHALL carry only the answer and its citations, the index summary, the
mail summary, the sessions list or record, or the JSON document.

#### Scenario: Progress goes to standard error

- **WHEN** indexing or a mail sync reports progress
- **THEN** the lines appear on standard error and standard output is empty in
  JSON mode, or holds the summary in text mode

## ADDED Requirements

### Requirement: The ask document carries the session

With `--json`, an `ask` document SHALL carry `session`, the id of the
conversation the exchange was added to, and an empty string when the run did
not use a session.

#### Scenario: A stored exchange names its session

- **WHEN** `ask --session <id> --json` runs
- **THEN** the document's `session` is the id

#### Scenario: A one-shot run names none

- **WHEN** `ask --json` runs without `--session`
- **THEN** the document's `session` is empty
