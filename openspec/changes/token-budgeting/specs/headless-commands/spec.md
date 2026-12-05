# Spec Delta

## ADDED Requirements

### Requirement: The ask document carries the prompt cost

With `--json`, an `ask` document SHALL also carry `prompt_tokens`,
`context_tokens`, `answer_tokens`, `sources_used`, and `sources_dropped`. The
token counts SHALL be estimates when the model has no local tokenizer.

#### Scenario: The cost is in the document

- **WHEN** `ask --json` answers
- **THEN** the document holds the prompt tokens, the window, the answer
  reserve, and the used and dropped passage counts
