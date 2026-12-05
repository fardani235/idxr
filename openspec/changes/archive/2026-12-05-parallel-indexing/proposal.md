# Proposal

## Why

An indexing run reads and chunks one file at a time. A folder of large PDFs
leaves the machine's cores idle while `pdftotext` and the chunker work, so a
first run or a settings rebuild takes much longer than the hardware needs.
The read step touches no shared state, and each file is already written in its
own transaction, so reading can run in parallel without changing what the
index holds.

## What Changes

- Read and chunk files with a bounded worker pool. The number of readers is
  fixed from the machine's cores, not a setting.
- Write the results through one collector, in the folder's file order, so
  chunk identifiers, progress, and the index are the same as a sequential
  run. SQLite keeps its single writer.
- Bound in-flight memory by a byte budget, because the per-file limit of a PDF
  is 256 MiB, and a worker count alone does not bound memory.
- Bound the number of concurrent `pdftotext` subprocesses separately, because
  each run has its own address-space limit.
- Report progress in file order. Workers never call `OnProgress`.
- Keep embedding, writes, maintenance, and the approximate-index build
  sequential, as they are today.
- No new configuration, no schema change, and no dependency. The index content
  and the summary stay the same.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `corpus-indexing`: progress is reported in the folder's file order, the
  index is the same as a run that reads one file at a time, and the memory and
  the number of PDF extractions are bounded by fixed limits.

## Impact

- `internal/index`: the per-file loop in `Indexer.Run` becomes a reader pool
  and an ordered collector, with a byte budget and a PDF semaphore. A
  per-file bound on heading-path bytes makes the Markdown charge a true
  upper bound, and the parser's heading records are part of that charge (see
  design.md, Implementation notes 6 and 11).
- `internal/chunk`: a section's heading path is built once and shared by its
  chunks, and the chunker keeps no table of characters or lines. The output
  is unchanged.
- `internal/extract`: the Markdown parser bounds its code block records, and
  PDF extraction bounds its page list and the text it returns (see design.md,
  Implementation notes 10).
- `index.ReadFile` reads a file into one buffer of its size. What it returns
  is unchanged.
- Tests for the same index, progress in file order, the bounds, and
  cancellation. A benchmark on a PDF-heavy folder records the speedup.
- No change to the configuration file, the index schema, the embedding loop,
  the maintenance step, or the vector index.
