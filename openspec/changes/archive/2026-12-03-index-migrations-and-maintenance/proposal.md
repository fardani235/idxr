# Proposal

## Why

An index of another schema version is deleted and rebuilt. Every file is read
again, every passage is embedded again, and on a remote backend the whole
corpus is sent again. A change that only adds a column pays the same price as
one that changes the chunk format, and the index is gone before anyone is told
why. Nothing reclaims space or optimises the full-text index after a large
change, and no size is reported.

## What Changes

- Versioned schema steps. An index of an older schema is carried forward in
  place by a chain of steps, each in a transaction, when the steps can keep
  the stored chunks and vectors. A step may be declared destructive; only
  then is the index discarded.
- An index written by a newer build is refused with a message, not deleted.
- A destructive upgrade is disclosed. The result names the reason and the
  number of passages embedded, with the backend and its address when it is
  remote. `doctor` says whether the next run upgrades or rebuilds.
- Maintenance after a full rebuild or a large change: `ANALYZE`, full-text
  optimisation, and `VACUUM` when pages were freed. The result reports the
  index size and the vector size.
- The headless `index` document gains the index size, the vector size, and
  whether maintenance ran. The text form reports the sizes on standard error.
- Out of scope: keeping vectors across a destructive rebuild. A rebuild still
  re-embeds the corpus.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `corpus-indexing`: adds the upgrade contract, the disclosure of a
  destructive upgrade, and index maintenance with reported sizes.
- `headless-commands`: the `index` document carries the two sizes and whether
  maintenance ran.

## Impact

- `internal/index`: a migration registry and planner, an upgrade path in the
  open, maintenance on the store, and two size fields on the summary.
- `internal/session`: the open reports the reason for a rebuild rather than a
  bool, and passes it to the indexer.
- `internal/tui`: one note names the reason and the re-embedding that
  followed.
- `cmd/idxr`: the `index` document and its text form gain the sizes; the
  doctor wording names an upgrade or a rebuild.
- No configuration or dependency change. The current schema version stays 1
  until the next real schema change; this change ships the engine and its
  tests.
