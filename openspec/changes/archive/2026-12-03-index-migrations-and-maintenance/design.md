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

## Decisions made during implementation

These were decided while applying the change, where the design left a choice
or the code showed a gap.

- **`PlanUpgrade`, not `Plan`.** Go does not allow a function and a type of
  one name. The type is `Plan`, the planner is `PlanUpgrade(from)`.
- **Only the canonical decimal form is a version.** A recorded version with a
  sign, a space, a leading zero, or any other text is "no usable version" and
  a rebuild. A run of digits too long to be a number is a newer version and
  is refused, not rebuilt. The reason for a rebuild is built from version
  numbers only, never from text read out of the index.
- **A read that failed is not a schema mismatch.** The old open reported any
  failure to read the index as another schema version, and the write path
  then deleted it. Now only a file SQLite rejects as not a database, a
  database without a `meta` table, and a recorded older version lead to a
  rebuild. A busy database, an input error, or a permission error is
  returned as the error it is.
- **The version is read before anything is written.** The journal mode is no
  longer set when the file is opened, because switching it writes the file.
  It is set once the index is this build's: on creation, on an open of the
  current version (a no-op on a write-ahead-log index), and after an upgrade.
  A newer index is refused before the wait for the write lock.
- **The upgrade transaction checks itself.** It runs `PRAGMA
  foreign_key_check` before the version is written, writes the version with
  a compare-and-set on the planned version, and turns a panic in a step into
  an `*UpgradeError`. The open lock is released while steps run; the write
  lock is what keeps writers out.
- **The log is removed before the database** on a destructive rebuild, so a
  process killed part way leaves a consistent old database, not a new
  database next to an old log.
- **The reason for a rebuild is recorded in the new index** (`meta`
  `rebuild_reason`) until a run has completed, embedded, and reported it.
  The run that rebuilds is not always the run that indexes: it can be
  interrupted, or its embedding backend can fail. Without the record, the
  run that sends every passage again said nothing about a rebuild.
- **A remote configuration is refused before a destructive rebuild, not
  after.** The egress confirmation lives in the index and goes with it. The
  session now reads the plan first and returns the `*EgressError` while the
  old index is still on disk. A file this build cannot read as a database is
  discarded by the same open, so it counts as a rebuild too and is left in
  place. Carrying the confirmation across a rebuild was rejected: a file
  whose schema this build does not understand is not trusted for a security
  decision.
- **`ask` discloses a rebuild too.** It indexes before it answers, so it can
  be the run that rebuilds. The disclosure is a warning in `index` and
  `ask`: `--quiet` does not hide it, the document carries it (`warning`,
  `warnings`), and an interrupted or failed run prints it as well.
- **No new document keys beyond the spec.** The embedded count, the backend,
  and the address are in the `warning` text and the `rebuilt` reason, not in
  keys of their own.
- **Sizes.** The summary carries sizes only for a run that was maintained,
  as the corpus-indexing scenario says; the `index` document measures them
  for every run, as the headless-commands requirement says. The text line is
  printed only for a maintained run, and also with `--quiet`: it is a
  result, not progress, like the rebuild warning. The index size is the size
  of the database (`page_count` times `page_size`); a checkpoint after the
  compaction makes the file that size, unless a reader in another process
  holds it back for the moment.
- **Binary units.** The sizes are written as the doctor writes them, "12.3
  MiB", not "12.3 MB".
- **One sentence for both kinds of rebuild.** A change of the chunk settings
  and a schema rebuild are both reported as "The index was rebuilt because
  ...", in place of "Every file was re-read because ...".
- **`SetMigrationsForTest`.** The registry is replaced through one exported
  function so tests in other packages can exercise an upgrade. Nothing
  outside a test calls it.

## Open Questions

None that change this design. A manual rebuild command and cross-rebuild
vector reuse are deliberately left out.
