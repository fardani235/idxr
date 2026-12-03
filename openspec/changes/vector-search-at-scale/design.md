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
	ExactMax  int // 250_000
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
| up to `ExactMax` (250,000) | `Exact`, the disk scan |
| above | `IVF` when the stored index is valid, `Exact` otherwise |

The first size is about 39 MB of vectors; the second keeps one exact scan
under a second on this machine (checked by the benchmark in task 5). The
indexer builds the approximate index only above `ExactMax`.

### The exact disk scan

- Pages by keyset: `SELECT chunk_id, dims, scale, blob FROM vectors WHERE
  chunk_id > ? ORDER BY chunk_id LIMIT ?`, one page of `Page` rows.
- One reader and `Workers` scorers; a page is scored in pieces; a shared
  top-k (the candidates, at most 20) sits behind a mutex. Memory is a few
  pages plus the top-k, and does not grow with the corpus.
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
`_backend`, `_dims`, `_count`, `_lists`, `_probes`, `_built_ns`.

- Valid means: state `complete`, the recorded model, backend, and dimensions
  match the index, and the recorded count equals the vector count.
- After an embedding run, under the write lock:
  - at or below `ExactMax`: no build; a larger index that remains is not
    used and not deleted;
  - above `ExactMax` with no valid index: build;
  - valid with new vectors: assign them to their nearest lists; when the new
    share passes **20 percent** of the count, rebuild instead.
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

## Open Questions

None that change this design. HNSW and an external vector store are left out.
