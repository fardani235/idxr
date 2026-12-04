# Spec Delta

## ADDED Requirements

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
