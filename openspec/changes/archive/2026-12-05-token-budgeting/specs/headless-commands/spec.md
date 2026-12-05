# Spec Delta

## MODIFIED Requirements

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

## ADDED Requirements

### Requirement: The ask document carries the prompt cost

With `--json`, an `ask` document SHALL also carry `prompt_tokens`,
`context_tokens`, `answer_tokens`, `sources_used`, and `sources_dropped`. The
token counts SHALL be estimates when the model has no local tokenizer.

#### Scenario: The cost is in the document

- **WHEN** `ask --json` answers
- **THEN** the document holds the prompt tokens, the window, the answer
  reserve, and the used and dropped passage counts
