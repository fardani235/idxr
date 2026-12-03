# Proposal

## Why

Meaning-based search loads every stored vector into memory and scans them
linearly. At 784 bytes per passage and 768 dimensions that is 157 MB at
200,000 passages and 784 MB at one million, before a question is asked. The
200,000 passage ceiling is a warning only. A corpus that grows past it either
exhausts memory or makes every question pay for a full scan. The scan is also
the retrieval abstraction, so replacing it touches the engine.

## What Changes

- An interface in front of meaning-based retrieval: rank a query against the
  stored vectors, and report the index's kind and size.
- Three implementations:
  - an in-memory exact scan for a small corpus, the current behaviour;
  - a disk-backed exact scan that streams the vectors in pages with bounded
    workers, for a larger one;
  - an approximate index, an inverted file of k-means lists, for the largest.
    It is built during indexing and probed with a bounded number of lists.
- Automatic selection by vector count and by the presence of a valid
  approximate index. No configuration key.
- Freshness: a model, backend, or dimension change invalidates the
  approximate index; new vectors are assigned to the nearest list; a large
  drift rebuilds it. A missing or stale index falls back to the exact scan.
- Reporting: the chosen index, its estimated memory, and the approximate
  index's build time appear in the index summary, the `index` document, and
  the doctor.
- Schema version 2 adds the two approximate-index tables through the versioned
  migration, so an existing index upgrades in place without re-embedding.
- Out of scope: an external vector database, an HNSW implementation, a GPU,
  and a setting for the index kind.

## Capabilities

### New Capabilities

- `vector-search`: how meaning-based candidates are found as the corpus
  grows: the choice of exact scan or approximate index, the memory bound, the
  exact parity of the disk scan, the quality and freshness of the approximate
  index, and what the tool reports about it.

### Modified Capabilities

- `headless-commands`: the `index` document carries the vector index kind, its
  estimated memory, and its build time.

## Impact

- A new `internal/vecindex` package with the interface, the two exact
  implementations, and the approximate one.
- `internal/search` uses the interface instead of the in-memory set.
- `internal/index`: schema version 2 and the vectors table read by page and by
  list; the build and its reporting on the summary.
- `cmd/idxr`: the `index` document gains the three fields.
- `internal/doctor`: the index check names the vector index in use.
- No dependency and no configuration key. The exact results do not change;
  the approximate mode is new and reported.
