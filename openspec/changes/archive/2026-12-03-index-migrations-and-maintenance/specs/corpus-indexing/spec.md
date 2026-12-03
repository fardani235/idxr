# Spec Delta

## ADDED Requirements

### Requirement: Index schema upgrades

An index of an older supported schema SHALL be carried forward by versioned
steps when the steps can keep the stored chunks and vectors. Each step SHALL
run in a transaction, and a failed step SHALL leave the index at its previous
version and usable. An index written by a newer build SHALL be refused, not
deleted.

#### Scenario: An older index is upgraded in place

- **WHEN** an index of an older schema with chunks and vectors is opened
- **THEN** the steps run, the recorded version becomes the current one, and the
  file, chunk, and vector counts are unchanged

#### Scenario: A step fails

- **WHEN** a migration step returns an error
- **THEN** the index keeps its previous version and rows, and the run reports
  the failure without rebuilding

#### Scenario: The index is newer than the build

- **WHEN** the index records a schema version newer than this build knows
- **THEN** the tool refuses it and names the version, and does not delete it

### Requirement: A destructive upgrade is disclosed

When an upgrade needs the index discarded, the tool SHALL name the reason in
the result and SHALL report how many passages were embedded again, with the
embedding backend and, for a remote backend, its address. The doctor SHALL say
whether the next run upgrades or rebuilds.

#### Scenario: A rebuild names its cost

- **WHEN** a destructive upgrade discards the index and the run embeds again
- **THEN** the result names the reason and the number of passages embedded,
  with the backend and its address when it is remote

#### Scenario: The doctor names what comes next

- **WHEN** `doctor` examines an index of an older schema
- **THEN** it says that the next run upgrades the index, or that it rebuilds
  it when the step is destructive

### Requirement: Index maintenance

After a full rebuild or a large change, the tool SHALL analyse the database,
optimise the full-text index, and compact the database when pages were freed.
The result SHALL report the index size and the vector size.

#### Scenario: A rebuild is maintained

- **WHEN** the chunk settings changed and the index was rebuilt
- **THEN** the analysis and the full-text optimisation ran, the database was
  compacted, and the result reports the index and vector sizes

#### Scenario: A small change is not maintained

- **WHEN** a run changes one note in a folder of a thousand unchanged notes
- **THEN** the maintenance does not run, and the result reports no sizes for it

#### Scenario: Removed files free pages

- **WHEN** a run removes files and the database has free pages
- **THEN** the database is compacted and the reported index size is the size
  after compaction
