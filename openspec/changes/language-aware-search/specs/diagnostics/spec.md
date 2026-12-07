# Spec Delta

## ADDED Requirements

### Requirement: The index check names the keyword tokenizer

The index check SHALL name the keyword tokenizer recorded in the index:
`english`, `unicode`, or `trigram`. The detail SHALL be read from the index
and SHALL NOT contact a model. An index that records no tokenizer SHALL be
reported as `english`, which is what such an index was built with.

#### Scenario: The tokenizer is in the index line

- **WHEN** `idxr doctor` examines an indexed folder
- **THEN** the index check names the tokenizer next to the file and passage
  counts

#### Scenario: A missing record

- **WHEN** an index of this schema records no tokenizer
- **THEN** the index check names `english`
