# Spec Delta

## ADDED Requirements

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
