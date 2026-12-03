# Spec Delta

## ADDED Requirements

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
