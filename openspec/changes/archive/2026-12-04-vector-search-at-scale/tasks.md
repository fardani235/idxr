# Tasks

## 1. Schema version 2

- [x] 1.1 Add the `vector_lists` and `vector_map` tables as one non-destructive step and raise `SchemaVersion` to 2. Verify: a version 1 index that holds chunks and vectors upgrades in place through `OpenUpgrade`, the file and vector counts are unchanged, and nothing is embedded again; a version 3 index is refused.

## 2. The interface and the exact paths

- [x] 2.1 Create `internal/vecindex` with `Kind`, `Index`, `Options`, `Defaults`, and `Open`; the memory implementation wraps `vec.Set`; the disk implementation reads keyset pages with bounded workers and the same tie-break. Verify: one index scanned both ways gives identical chunk ids, scores, and order; a large synthetic store stays under a fixed allocation bound in the disk mode; a cancelled context stops between pages.
- [x] 2.2 Give `search.Engine` the interface instead of the cached set: open lazily, close on `Invalidate`, and keep the one-time notice on failure. Verify the existing search tests and the hybrid mode behave the same, and that a failing open disables meaning-based search with the notice.

## 3. The approximate index

- [x] 3.1 Build it: a bounded sample, k-means with the stated iterations, int8 centroids, assignment in transactions of 10,000 rows, and the state meta written last. Verify a build on a synthetic corpus: every vector is mapped, the state is complete, the lists and counts are recorded, and a cancelled or failed build leaves `building`, which queries ignore.
- [x] 3.2 Query it: score the centroids, read the best `Probes` lists through the map in pages, score exactly, and return the top k. Verify recall of at least 0.90 against the exact ranking on the synthetic corpus at k = 10, that no more than `Probes` lists are read, and that an invalid index falls back to the exact scan.
- [x] 3.3 Keep it fresh: assign new vectors to their nearest lists after an embedding run, invalidate on a model, backend, or dimension change, and rebuild when the new share passes 20 percent. Verify each case with the store and the meta keys.

## 4. Selection, reporting, and documentation

- [x] 4.1 Select by the two thresholds, fill `Summary.VectorIndex`, `VectorIndexBytes`, and `VectorBuild`, add the three `index` document keys, the doctor's detail, and the terminal note. Verify with tests for each mode, the document key set, and the doctor output.
- [x] 4.2 Add the three modes, the thresholds, the build, the recall floor, and the fallback to `README.md`.
- [x] 4.3 Benchmark 100,000 and 1,000,000 synthetic vectors: the query latency of each mode, the build time and memory of the approximate one, and the exact scan's memory. Record the numbers in `design.md` and adjust the thresholds or probes only from those numbers.

## 5. Verification

- [x] 5.1 Run `gofmt -l .`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `openspec validate vector-search-at-scale --strict`. Verify all pass.

## 6. Review fixes

- [x] 6.1 Drop the approximate-index record when the chunk settings change, and when a run removes every vector, so a rebuilt corpus with the recorded count is never covered by the old record. Verify with a page-minimum change and with an empty folder that is filled again.
- [x] 6.2 Mark the approximate index building before the sample and the clustering pass, so a cancel or a failure in that pass is never taken for a complete index. Verify a build cancelled before its first assignment leaves the state building.
- [x] 6.3 Update the README: the build is paid again when the index no longer covers the folder, not only when it grew by a fifth.

## Workflow follow-up

- Archive the change after review and after the tasks are complete.
- The next change is W2.9, parallel indexing. Do not add parallel indexing, HNSW, or a configuration key for the index kind here.
