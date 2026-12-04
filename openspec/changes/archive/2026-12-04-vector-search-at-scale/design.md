# Design

## Context

See `proposal.md` for motivation. Today:

- `internal/vec/vec.go` holds `Set`, every vector in one flat int8 block, with
  `TopK` scanning it across goroutines. Cosine is computed on the int8 values
  because the per-vector scale cancels; ties are broken by chunk id.
- `internal/search/search.go` caches a `*vec.Set` loaded by `Store.Vectors`,
  which reads the whole `vectors` table into memory. `VectorState` decides
  whether meaning-based search can run.
- `internal/index` stores `vectors(chunk_id, dims, scale, blob)` with a
  foreign key to chunks. `EmbeddingState` holds the model, backend,
  dimensions, and counts.
- The indexer warns above `ChunkCeiling` (200,000 chunks) but still loads
  everything.
- The versioned migration engine is in place (`SchemaVersion` 1, steps,
  `OpenUpgrade`), and the index summary, the `index` document, and the doctor
  already report counts and sizes.

## Goals / Non-Goals

**Goals:**

- Meaning-based search stays fast and bounded in memory at a million vectors.
- The exact result does not change when it is read from disk instead of
  memory.
- An approximate index exists above the threshold, with a measured recall
  floor and a fallback to the exact scan.
- The choice, the memory, and the build time are visible.

**Non-Goals:**

- HNSW, a second approximate family, or an external vector database.
- A configuration key for the index kind; the thresholds are constants.
- Approximate search below the large threshold, or changing the embedding
  model, the quantisation, or the fusion.
- Building the approximate index outside an indexing run.

## Decisions

### A package and an interface

```go
package vecindex

type Kind string

const (
	Memory Kind = "memory" // the exact scan, all vectors in memory
	Exact  Kind = "exact"  // the exact scan, read from disk in pages
	IVF    Kind = "ivf"    // the approximate inverted file
)

type Index interface {
	TopK(ctx context.Context, query []float32, k int, minScore float32) ([]vec.Scored, error)
	Dims() int
	Len() int
	Kind() Kind
	Close() error
}

type Options struct {
	MemoryMax int // 50_000
	ExactMax  int // 100_000 (250_000 before the benchmark; see Benchmark)
	Page      int // 1_024 vectors per read
	Probes    int // 16 lists per query
	Workers   int // GOMAXPROCS
}

func Defaults() Options
func Open(store *index.Store, st index.EmbeddingState, o Options) (Index, error)
```

The engine holds one `Index`, opened lazily on the first meaning-based query
and closed by `Invalidate`. `vecindex` imports `index` and `vec`; `search`
imports `vecindex`. No cycle.

### Selection

`Open` chooses by the vector count:

| Count | Index |
|---|---|
| at most `MemoryMax` (50,000) | `Memory`, the current `vec.Set` |
| up to `ExactMax` (100,000) | `Exact`, the disk scan |
| above | `IVF` when the stored index is valid, `Exact` otherwise |

The first size is about 39 MB of vectors; the second keeps one exact scan
near a second on this machine. It was 250,000 until the benchmark of task 4.3
measured the scan; see Benchmark. The indexer builds the approximate index
only above `ExactMax`.

### The exact disk scan

- Pages by keyset: `SELECT chunk_id, dims, scale, blob FROM vectors WHERE
  chunk_id > ? ORDER BY chunk_id LIMIT ?`, one page of `Page` rows.
- `Workers` readers, each over its own range of chunk ids, each scoring the
  page it read before it reads the next; a shared top-k (the candidates, at
  most 20) sits behind a mutex. Memory is `Workers` pages plus the top-k, and
  does not grow with the corpus. (First designed as one reader and `Workers`
  scorers; reading is what costs, so the readers are what is parallel. See
  Implementation notes.)
- The score is the same cosine on int8 values with the per-row scale
  cancelled, and the same tie-break (score, then id), so the ranking is the
  one `Set.TopK` produces. A row of another size is skipped, as `Vectors`
  does.
- The context is checked between pages.

### The approximate index

Schema version 2 adds two tables through one non-destructive step:

```sql
CREATE TABLE vector_lists(
  list_id INTEGER PRIMARY KEY,
  centroid BLOB NOT NULL,   -- int8, dims values
  scale   REAL NOT NULL,
  count   INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE vector_map(
  chunk_id INTEGER PRIMARY KEY REFERENCES vectors(chunk_id) ON DELETE CASCADE,
  list_id  INTEGER NOT NULL REFERENCES vector_lists(list_id) ON DELETE CASCADE
);
CREATE INDEX vector_map_list ON vector_map(list_id);
CREATE INDEX vectors_dims ON vectors(dims);  -- added during apply: counting
```

- `nlist = clamp(ceil(sqrt(n)), 64, 4096)`.
- Build: a random sample of at most 50,000 vectors (int8, about 38 MB at 768
  dimensions) is clustered with k-means for 10 iterations; the centroids are
  quantized to int8 with a scale. Every vector is then assigned to its
  nearest centroid by streaming the table, and the pairs are written in
  transactions of 10,000. A `vector_index_state` meta value is `building`
  until the last transaction writes `complete`.
- Query: the centroids are scored against the query; the best `Probes` (16)
  lists are read through the map in pages; the vectors in them are scored
  exactly. Memory is the centroids (at most 3 MB at 4096 lists and 768
  dimensions), the probed lists, and the pages.
- Recall floor: at least **0.90** against the exact ranking on a synthetic
  corpus of 20,000 vectors in 64 dimensions, with k = 10 and the default
  probes. The test fails below the floor; `Probes` may rise to meet it, and
  the number is reported.
- The approximate result is approximate: the relevance floor applies to the
  cosine that was computed, and the fusion is unchanged.

### Freshness and the build

Meta keys: `vector_index_state` (`building` or `complete`), `_model`,
`_backend`, `_dims`, `_count`, `_lists`, `_probes`, `_built_ns` (when the
build finished, Unix nanoseconds), `_took_ns` (how long it ran), and
`_assigned` (the vectors added to the lists since the build).

- Valid means: state `complete`, the recorded model, backend, and dimensions
  match the index, and the recorded count equals the vector count.
- After an embedding run, under the write lock:
  - at or below `ExactMax`: no build; a larger index that remains is not
    used and not deleted;
  - above `ExactMax` with no valid index: build;
  - valid with new vectors: assign them to their nearest lists; when the
    vectors assigned since the build pass **20 percent** of the count,
    rebuild instead. The share is cumulative, so many small runs rebuild as
    one large run does.
- A model, backend, or dimension change deletes the vectors (as today); the
  map cascades away and the index becomes invalid. The next run that embeds
  builds again.
- A cancelled or failed build leaves the state `building`, which queries
  ignore; the next run starts over. A build failure is a warning, and the
  exact scan keeps answering.
- The build runs as a progress phase `ivf`, after embedding, and its time is
  recorded.

### Reporting

- `Summary` gains `VectorIndex` (kind), `VectorIndexBytes` (estimate), and
  `VectorBuild` (time).
- Estimates: `memory` n × 784 bytes; `exact` `Page × dims × Workers`; `ivf`
  `(nlist + Probes × ceil(n/nlist)) × dims` plus a few pages.
- The `index` document gains `vector_index`, `vector_index_bytes`, and
  `vector_build_ms`.
- The doctor's index check appends the kind, the probes, the memory, and the
  build age.
- The terminal notes a completed approximate build once; the status line
  still says "keyword + meaning".

### The engine

`Engine.vectors *vec.Set` becomes `Engine.vindex vecindex.Index`:

- `vectorSearch` calls `vecindex.Open` on the first question, with
  `vecindex.Defaults()`, and caches it.
- `Invalidate` closes and drops it, as it drops the set today.
- An open or `TopK` failure disables meaning-based search for the run with
  the one-time notice, exactly as a backend failure does now.
- `VectorState`, the relevance floor, the fusion, and the hits stay as they
  are.

## Risks / Trade-offs

- The build is the largest new piece. At a million vectors it reads and
  clusters about 38 MB of samples and writes a map of 8 to 12 bytes per
  vector; it runs during indexing and can take minutes. It is interruptible
  between pages, and a partial map is ignored.
- Recall on real corpora may fall below the floor. The number of probes is
  the knob; the test corpus is the gate, not a guarantee.
- The exact disk scan is slower than the in-memory one. The thresholds come
  from the benchmark; a wrong threshold shows up as a slow question.
- The first real schema migration runs here: additive, tested with a version
  1 index that holds vectors, and re-embeds nothing.
- The map costs index space. It is derived and can be thrown away by deleting
  the two tables.

## Migration Plan

Version 1 to 2 is additive, so `OpenUpgrade` applies the step in place and
keeps chunks and vectors. An older build refuses a version 2 index under the
newer-version rule. Deleting the two tables or the meta keys forces a rebuild
of the derived index; no user data is involved.

## Implementation notes

Decisions taken while the change was applied, where the design was silent or
turned out wrong. Each is covered by a test named after the task.

- **The build lives in `internal/index`, the queries in `internal/vecindex`.**
  `vecindex` imports `index`, and the indexer has to build, so
  `Store.BuildVectorIndex` and `Store.AssignVectors` are in `index`. The
  k-means is in `internal/vec` (`KMeans`, `Nearest`), next to the scan.
- **One place chooses.** `Store.PlanVectors` makes the choice and the
  estimate. `vecindex.Open`, the indexing summary, and the doctor all call
  it, so what is reported is what answers.
- **Schema version 2 also adds `vectors_dims`.** A vector is stored inline,
  so `count(*)` on `vectors` walks the whole table: 89 ms at 100,000 vectors
  and about a second at a million, and every question counts the vectors
  (to know whether meaning-based search is usable, and whether the
  approximate index still covers them). With the index the count at a million
  is 12 ms. It also finds the vectors that are in no list without reading
  the ones that are. The step stays additive; creating the index reads the
  vectors table once during the upgrade.
- **`_built_ns` is a time, and two keys were added.** The doctor reports the
  build's age and the summary its duration, so the meta holds both:
  `vector_index_built_ns` (Unix nanoseconds) and `vector_index_took_ns`.
  `vector_index_assigned` counts the vectors added since the build, which is
  what makes the 20 percent rule cumulative.
- **The disk scan has one reader per worker.** Reading a row costs about ten
  times what scoring it does, so scorers behind one reader would idle. The
  chunk ids are split into `Workers` ranges and each worker reads and scores
  its own. The memory is still `Page × dims × Workers`, and the ranking is
  unchanged because the order is total (score, then chunk id).
- **Rows are selected by size and type in SQL** (`dims = ?`, `typeof(blob) =
  'blob'`, `length(blob) = ?`), and every read is bounded (a page of at most
  65,536 rows, at most 4,096 lists, at most 16,384 dimensions). The index
  file is read as data that may not be what this build wrote.
- **The approximate index checks itself on every query.** It compares the
  record it was opened under, and the vector count, before and after reading
  the lists, and answers with the exact scan when either moved: another run
  may be building, or may have embedded vectors it has not assigned yet. So
  a stale index never answers, also inside a process that opened it earlier.
- **Vectors that leave are handled without a build.** A removed file takes
  its vectors and their map rows along; the next run that embeds recounts
  the lists and the record. A keyword-only run does not touch the
  approximate index, so after it removed vectors the index is behind and the
  exact scan answers until a run with embeddings follows.
- **The record cannot outlive its vectors.** A chunk-settings rebuild drops
  the approximate-index record with the chunks, and a run that removes every
  vector drops it as well. The build also marks the index building before it
  reads the sample and runs the clustering, so a cancel or a failure in that
  pass is never taken for the complete index it replaces. Without this, a
  rebuilt corpus that reaches the old count would make the old record valid
  while no vector is in a list, and a question would silently find no
  meaning-based passage.
- **The sample is also bounded in bytes** (128 MiB), for vectors much larger
  than 768 dimensions.
- **`Index.Close` releases nothing and breaks nothing.** No implementation
  holds a file or a connection, and the engine may close its index while a
  question is still being answered.
- **`vector_index` is `none` when the index holds no embeddings**, so the key
  is always one of four words.
- **The `ChunkCeiling` warning is gone.** It said meaning-based search would
  be slow above 200,000 chunks, which is what this change fixes.
- **Recall is measured on clustered vectors.** The test corpus is 20,000
  vectors of 64 dimensions around 400 random directions with as much noise
  as signal. Embeddings of real text cluster by topic; vectors with no
  structure at all would not, and an inverted file is the wrong index for
  them. Measured: mean recall 0.991 at k = 10 over 200
  queries, reading at most 16 of 142 lists and 2,559 of 20,000 vectors.
- **Two seams for tests.** `index.SetVectorLimitsForTest` lowers the sizes so
  a folder of a few notes reaches the disk scan and the approximate index
  through the commands, the doctor, and the terminal; it is not a setting.
  `index.FillVectorsForTest` adds synthetic passages for the parity, recall,
  and benchmark tests. Both follow `SetMigrationsForTest`.
- **Older tests start from a real version 1 index.** The tests of the
  migration engine pretended versions 2 and 3 from a shipped version 1. They
  now build their fixture as a version 1 index (without the new tables), and
  one new test upgrades such an index with the shipped step.

## Benchmark

`TestScaleBenchmark` in `internal/vecindex`, run as

```sh
IDXR_BENCH_VECTORS=1000000 IDXR_BENCH_DIMS=768 go test ./internal/vecindex -run TestScaleBenchmark -v -timeout 3h
```

Measured on a laptop with two cores and four threads (Intel i7-6600U,
2.6 GHz), Go 1.26.11, while other jobs kept the load average between 9 and
15. The times are therefore upper bounds for this machine, and the ratios
between the modes are what to read. Synthetic vectors of 768 dimensions around
2,000 directions; latency is the median of 20 questions (8 for the exact
scans at a million); memory is the peak rise of the live heap during the
questions.

| | 100,000 vectors | 1,000,000 vectors |
| --- | --- | --- |
| Vectors on disk | 73 MB | 732 MB |
| `memory`: load once, then one question | 1.5 s, then 94 ms; 84 MB held | not used |
| `exact`: one question, one reader | 1.33 s | 15.6 s |
| `exact`: one question, four readers | 0.98 s; 6 MB | 11.9 s; 7 MB |
| `ivf`: build | 1 min 21 s, 317 lists | 20 min 12 s, 1,000 lists |
| `ivf`: one question, 8 lists read | 21 ms | 262 ms |
| `ivf`: one question, 16 lists read | 33 ms; 3 MB | 380 ms; 2 MB |
| `ivf`: one question, 32 lists read | 57 ms | 601 ms |
| Counting the vectors | 5 ms | 12 ms |

What the numbers decided:

- **`ExactMax` is 100,000, not 250,000.** The exact scan from disk costs
  about 10 to 12 microseconds a vector here, nearly all of it reading rows
  through SQLite. That is one second at 100,000 vectors and would be three
  at 250,000. Above 100,000 the approximate index answers 30 times faster.
- **`MemoryMax` stays 50,000.** The scan in memory is ten times faster than
  the scan from disk, and at 100,000 vectors it would hold 84 MB. 39 MB is
  the bound the design chose; between the two sizes a question takes half a
  second to a second.
- **`Probes` stays 16.** Recall on this corpus was 1.000 at 8, 16, and 32
  lists, so it does not separate them: the corpus is cleanly clustered. The
  recall test corpus is the gate (0.991 at 16). Doubling the probes roughly
  doubles the time, and 16 leaves a margin over 8 for text that clusters
  less cleanly.
- **Four readers beat one** by a quarter to a third, on two cores under
  load. The scan keeps one reader per worker.
- **Counting needed the index.** Before `vectors_dims`, counting 100,000
  vectors took 89 ms, more than the whole approximate query now takes.
- **The build is slow and is paid once.** It is arithmetic: ten k-means
  iterations over 50,000 samples and one assignment of every vector, each
  against every centroid. 20 minutes at a million on this machine under
  load; it scales with the cores. Its heap rose by 5 MB while it assigned;
  the sample it clusters first is 38 MB by construction and was freed before
  that was measured. A sample of 64 vectors a list was tried: it halved the
  build at 100,000 and cost two points of recall on the test corpus, so the
  sample stays as designed.
- The memory bound holds: no mode but `memory` rose by more than 7 MB at
  either size.

## Open Questions

None that change this design. HNSW and an external vector store are left out.
