# vector-search Specification

## Purpose

Defines how meaning-based candidates are found as a corpus grows: an exact
scan in memory or on disk, an approximate index above a threshold, the memory
bound, the freshness of the approximate index, and what the tool reports about
it.

## Requirements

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

### Requirement: Query memory is bounded

Answering one meaning-based query in the disk-backed or approximate mode SHALL
use memory bounded by a fixed page and list size, and SHALL NOT grow with the
number of stored vectors. The in-memory mode SHALL be used only below the
first size.

#### Scenario: A large corpus does not fill memory

- **WHEN** a query runs against a corpus at the largest test size
- **THEN** the allocation stays under a fixed bound, and the whole vector set
  is not read into memory

### Requirement: The disk scan matches the memory scan

The disk-backed exact scan SHALL return the same ranked list as the in-memory
scan for the same stored vectors, including the tie-break.

#### Scenario: The same index ranks the same

- **WHEN** one index is scanned in memory and from disk with the same query
- **THEN** both return the same chunk identifiers, scores, and order

### Requirement: The approximate index reaches its recall floor

The approximate index SHALL probe a bounded number of lists and SHALL reach at
least the stated recall against the exact ranking on the test corpus.

#### Scenario: Recall clears the floor

- **WHEN** the approximate index answers the test queries
- **THEN** its recall against the exact ranking is at least the stated floor,
  and no more than the stated number of lists is probed

### Requirement: The approximate index is kept fresh

The approximate index SHALL be invalidated by a change of embedding model,
backend, or dimensions, and by a re-embedding. New vectors SHALL be assigned
to the nearest list, and the index SHALL be rebuilt when the newly assigned
share passes the stated fraction. A stale index SHALL never answer a query.

#### Scenario: A model change invalidates it

- **WHEN** the embedding model recorded in the index differs from the
  configured one
- **THEN** the approximate index is not used and the exact scan answers

#### Scenario: New vectors are assigned

- **WHEN** a run embeds vectors that the approximate index does not hold
- **THEN** they are assigned to their nearest list

#### Scenario: A large drift rebuilds it

- **WHEN** the newly assigned share passes the stated fraction
- **THEN** the approximate index is rebuilt during indexing

#### Scenario: A failed build falls back

- **WHEN** the approximate index cannot be built or read
- **THEN** the exact scan answers and the run reports the failure as a warning

### Requirement: The chosen index is reported

The index summary, the `index` document, and the doctor SHALL report the
vector index kind, the estimated memory it uses, and the build time of the
approximate index.

#### Scenario: The summary names the index

- **WHEN** an indexing run selects or builds a vector index
- **THEN** its summary names the kind and the estimated memory

#### Scenario: The doctor names the index

- **WHEN** the doctor examines an index with vectors
- **THEN** the index check names the vector index in use and its memory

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
