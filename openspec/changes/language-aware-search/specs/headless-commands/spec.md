# Spec Delta

## ADDED Requirements

### Requirement: The index document carries the keyword tokenizer

With `--json`, the `index` document SHALL carry `tokenizer`, the tokenizer the
run used, and `keyword_rebuilt`, whether this run rebuilt the full-text table
for a changed tokenizer. The text summary SHALL stay one sentence. A result
line on standard error SHALL say when the keyword index was rebuilt, and
`--quiet` SHALL NOT hide it.

#### Scenario: The tokenizer is in the document

- **WHEN** `idxr index --json` finishes
- **THEN** the document names the tokenizer and whether the keyword index was
  rebuilt

#### Scenario: A rebuild is in the result line

- **WHEN** a run changes the tokenizer
- **THEN** standard error says the keyword index was rebuilt for it, and the
  summary sentence is unchanged

#### Scenario: A run that fails after it starts

- **WHEN** the run ends after it starts and before it reads the folder
- **THEN** the document still names the tokenizer from the configuration
