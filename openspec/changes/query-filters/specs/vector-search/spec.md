# Spec Delta

## MODIFIED Requirements

### Requirement: The scan is chosen by the corpus size

For an unfiltered question, the tool SHALL choose how meaning-based search
runs from the number of stored vectors: an in-memory exact scan below the
first size, a disk-backed exact scan up to the second, and the approximate
index above it. The choice SHALL be automatic, and it SHALL fall back to the
disk-backed exact scan when the approximate index is missing or stale.

#### Scenario: A small corpus stays in memory

- **WHEN** the index holds fewer vectors than the first size
- **THEN** the in-memory exact scan answers a query

#### Scenario: A larger corpus is scanned from disk

- **WHEN** the index holds more vectors than the first size and at most the
  second
- **THEN** the disk-backed exact scan answers

#### Scenario: The largest corpus uses the approximate index

- **WHEN** the index holds more vectors than the second size, a valid
  approximate index exists, and the question carries no filter
- **THEN** the approximate index answers

#### Scenario: The approximate index is missing

- **WHEN** the index holds more vectors than the second size and no valid
  approximate index exists
- **THEN** the disk-backed exact scan answers

## ADDED Requirements

### Requirement: A filtered query uses the filtered exact scan

When a question carries a filter, meaning-based search SHALL score only the
matching passages with an exact scan, whatever the corpus size and whether the
approximate index exists.

#### Scenario: A large corpus with a filter is scanned exactly

- **WHEN** the corpus is large enough for the approximate index and the
  question carries a filter
- **THEN** only the matching passages are scored exactly

#### Scenario: The filter matches no vector

- **WHEN** the filter matches no passage with a vector
- **THEN** meaning-based search returns nothing and does not fail
