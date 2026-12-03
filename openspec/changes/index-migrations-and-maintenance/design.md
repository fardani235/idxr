# Design

## Context

See `proposal.md` for motivation. The current behaviour:

- `internal/index/store.go` holds one `schema` string and `SchemaVersion`
  `"1"`. `Open` creates the schema when the file has none and returns a
  `*SchemaError` for any other version. `OpenOrRebuild` deletes the three
  index files and recreates them on that error. `OpenReadOnly` returns the
  same error without writing.
- `OpenOrRebuild` is the write path used by `internal/session`. The rebuild
  takes `write.lock` after releasing `open.lock` and rechecks the schema, so
  it never removes an index under a writer.
- Vectors have `ON DELETE CASCADE` on chunks, so anything that drops chunks
  drops the vectors.
- `syncMeta` deletes chunks and files when the chunk fingerprint changes;
  that is a deliberate re-chunk, not a schema concern.
- The full-text table is external-content over `chunks` with insert and
  delete triggers. There is an `integrity-check` statement already.
- The summary carries `Rebuilt` (reason), `Embedded`, and the counts. The
  terminal shows a note for a rebuilt index; the `index` command carries
  `rebuilt` and prints the embedded count.

The current schema version stays 1 in this change: no schema is changing yet.
The engine and its tests ship so that the next schema change (a tokenizer or
a section table) is a step, not a deletion.

## Goals / Non-Goals

**Goals:**

- An older index is carried forward in place when the change is additive.
- A rebuild happens only when the change cannot keep the data, and it is
  reported with its reason and its re-embedding cost.
- A run that rebuilt or changed a large part of the corpus leaves a
  maintained database, with its sizes reported.
- A newer index is never deleted by an older build.

**Non-Goals:**

- Keeping vectors across a destructive rebuild. It still re-embeds.
- A `--rebuild` flag or any repair command.
- Background or periodic maintenance; maintenance belongs to a run.
- Changing the chunking, the schema, or the full-text tokenizer now.

## Decisions

### A migration registry and a plan

```go
// Step moves the index from To-1 to To.
type Step struct {
	To          int
	Destructive bool
	Apply       func(ctx context.Context, tx *sql.Tx) error
}

// migrations is ordered and currently empty: the schema has not changed.
var migrations []Step
```

`Plan(from string)` parses the recorded version and returns:

```go
type Plan struct {
	From        int
	To          int
	Steps       []Step
	Destructive bool
	Reason      string // why a rebuild is needed, when it is
}
```

- Same version: an empty plan.
- Older version with a complete chain of non-destructive steps: the steps.
- Older version with a destructive step or a missing step: `Destructive`
  with a reason naming it.
- Newer version: a `*NewerSchemaError`, never a rebuild.

The registry is a package variable so a test can replace it with steps from
1 to 2, 2 to 3, and so on. The shipped list is empty, which is honest: no
real schema change exists yet, and an index of version 0 or below has no
path and is a rebuild.

### Applying a plan under the write lock

`OpenOrRebuild` becomes `OpenUpgrade(ctx, path) (s *Store, rebuilt string,
err error)`. It keeps the current sequence: open under `open.lock`, read the
version, and when a plan is needed, release `open.lock`, take `write.lock`,
reopen, and plan again (the file may have changed while waiting). Then:

- A non-destructive plan runs its steps in one transaction that also sets
  `meta.schema_version`, then commits. A failing step rolls back, and the
  error is an `*UpgradeError` naming the version; the index is untouched and
  still usable at the old version.
- A destructive plan closes the handle and deletes the three files, then
  creates a fresh index. `rebuilt` carries the reason, such as "the schema
  change needs a rebuild".
- A newer version returns `*NewerSchemaError`. Nothing is deleted; the
  message names both versions and says to use the newer build, or to remove
  the index to rebuild deliberately.

`Open` (the `ask --no-index` path) does not upgrade: it returns the same
`*SchemaError`, so a run that may not write cannot migrate. `OpenReadOnly`
returns a plan instead of a bare schema error, for the doctor.

### Disclosure

`session.Open` currently returns `Rebuilt bool`. It becomes a reason string,
forwarded to the indexer as `RebuildReason` so the summary carries it. After
the run:

- The terminal note reads "The index was rebuilt because <reason>." and,
  when passages were embedded, "N passages were embedded with <model>
  (<backend>)."
- The `index` command keeps `rebuilt` (now the reason) and adds the embedded
  count and the backend to its warning text and document. A remote backend
  names its address, so the egress is visible.
- The doctor uses `Plan` on the read-only index: "the next run upgrades this
  index" for a non-destructive plan, "the next run rebuilds this index
  because <reason>" for a destructive one, and a failure for a newer one.

### Maintenance

```go
type Maintenance struct {
	IndexBytes  int64
	VectorBytes int64
	Vacuumed    bool
}

func (s *Store) Maintain(ctx context.Context) (Maintenance, error)
```

`Maintain` runs, in order:

1. `INSERT INTO chunks_fts(chunks_fts) VALUES('optimize')`, to merge the
   full-text segments.
2. `ANALYZE`, for the query planner.
3. `VACUUM` when `freelist_count` is more than a tenth of `page_count`, so a
   compacted file is not rewritten for no reason.
4. Measures `index_bytes` from the file and `vector_bytes` from
   `sum(length(blob))` on `vectors`.

The indexer runs it after the file work, outside the per-file transactions,
when any of these holds:

- the chunk settings changed (`sum.Rebuilt != ""`);
- the session rebuilt the index (the upgrade reason);
- at least 100 files were read or removed in the run.

An error from `Maintain` becomes a summary warning, not a failed run: the
index is correct without it. The summary gains `IndexBytes`, `VectorBytes`,
`Maintained`, and `Vacuumed`; the `index` document gains `index_bytes`,
`vector_bytes`, and `maintained`. The text form writes one line on standard
error: "index 12.3 MB, vectors 2.1 MB".

`VACUUM` cannot run inside a transaction and cannot be interrupted in the
middle of the statement. It runs after the run's transactions, and the
database stays consistent if the process is killed during it.

### Version numbering and the first real step

`SchemaVersion` stays `"1"`. The next schema change raises it to `"2"` and
adds one `Step` with `To: 2`. A step that changes the full-text tokenizer or
the chunk table is marked destructive, because the external-content table and
the vectors cannot be carried across it without a re-chunk.

## Risks / Trade-offs

- A bad migration can block the tool until the next build. The failure leaves
  the old index intact, names the version, and the doctor's index check points
  at the file; a deliberate rebuild is removing the file, as today.
- FTS5 schema changes in a transaction are subtle. The rule is that anything
  touching the tokenizer or the table definition is destructive; additive
  tables and columns are steps.
- `VACUUM` on a large index is slow and cannot be cancelled mid-statement.
  The free-page threshold and the change threshold keep it off small runs.
- The maintenance thresholds are guesses (10 percent free pages, 100 files).
  They are constants in one place.
- Refusing a newer index is a behaviour change: the old code deleted it. That
  deletion was the larger risk.

## Migration Plan

No schema change and no data migration. Existing version 1 indexes are
unchanged by this build. A rollback removes the engine; the indexes stay at
version 1 and the old delete-and-rebuild path applies if an older build is
used again.

## Open Questions

None that change this design. A manual rebuild command and cross-rebuild
vector reuse are deliberately left out.
