# Design

## Context

See `proposal.md` for the motivation.

Today `Indexer.Run` walks the folder, then loops over the files in the order
`extract.Walk` returns them. For each file that is new or changed it calls
`ix.read` (read, parse, chunk) and then `ix.writeFile` (one transaction:
delete the old record, insert the file and its chunks). `ix.read` touches no
shared mutable state: it reads through `os.Root`, uses the read-only
`Settings`, uses the stateless `PDFExtractor`, and calls the pure `chunk`
functions. Only the write needs the single SQLite writer.

The bounds that shape the design:

- `MaxMarkdownBytes` is 16 MiB and `MaxPDFBytes` is 256 MiB.
- A PDF extraction already runs `pdftotext` under a per-run address-space
  limit. Several at once multiply that memory.
- `MaxChunksPerFile` is 50,000, so one file's result is bounded in chunk
  count, but not in bytes.
- `extract.Walk` returns lexical order. The write order decides the chunk
  identifiers, so it must not depend on which reader finishes first.

## Goals / Non-Goals

**Goals:**

- Use several readers for the read and chunk step, bounded by the machine.
- Keep the index, the summary, and the progress exactly as a sequential run
  produces them.
- Bound the memory of files in flight by bytes, not only by a worker count.
- Bound concurrent PDF extractions separately.
- Keep cancellation and the per-file transaction guarantees.

**Non-Goals:**

- Parallel embedding, writes, maintenance, or the approximate-index build.
  The embedding backend and SQLite are the limits there.
- A configuration key for the worker count, the byte budget, or the PDF
  slots. They are fixed constants.
- A schema change. The index layout does not move.
- Reading a file in pieces. `ReadFile` still holds one file in memory, which
  is what the byte budget accounts for.

## Decisions

### A reader pool with one ordered collector

The collector owns the file order, the skip decisions, the writes, the counts,
and `OnProgress`. A reader only reads and chunks.

- The collector walks `found` in order. An unchanged file is counted without
  a reader. A file to read is dispatched to a worker with its position.
- At most `workers` files are in flight. The collector starts the first
  `workers` files, then consumes results strictly in position order. A result
  that arrives early waits in a small map, so a slow file delays only the
  writes and progress after it, not the readers.
- `workers = min(runtime.GOMAXPROCS(0), len(todo))`, at least one. It is a
  constant derivation, not a setting.
- The worker calls `ix.read` and sends `(position, fileResult, error)`.
- The collector calls `ix.writeFile` in position order and then
  `ix.progress("files", position+1, total, rel)`. `Indexed` and `Unchanged`
  are counted there.
- A write error stops the collector, cancels the workers, and is returned as
  today. A `read` error is a cancellation, as today; a per-file problem is a
  status in the record and is written normally.

Alternative: workers write directly. Rejected: SQLite has one writer, and
the chunk identifiers would follow the finish order, so two runs of the same
folder could produce different indexes.

### A byte budget, not only a worker count

Readers acquire a budget before `read` and release it after the collector
writes the result. The budget is bytes, not files.

- Cost is the file size plus a reserve for the parsed text. The reserve is
  the larger of a fixed minimum and a fraction of the size; a PDF also
  accounts for its extraction output.
- The total budget is a fixed constant, for example 256 MiB. A file whose
  cost exceeds the budget is charged the whole budget, so it runs alone and
  is never refused. That keeps the bound without a special case that could
  deadlock.
- A reader waits for the budget with `ctx`, so a cancel releases the wait.

Alternative: `per-file limit × workers`. Rejected: four PDFs at the 256 MiB
limit would allow 1 GiB of input before the text, which is too much on a
small machine, and it grows with the worker count.

### A separate PDF extraction bound

A semaphore of two slots wraps `PDF.Pages`. It is acquired only for a PDF, so
a Markdown read does not consume a PDF slot. Each `pdftotext` already has its
own address-space limit; two at once is the fixed bound. The benchmark may
lower it to one if the measurements ask for it.

### Order, progress, and determinism

- The collector writes in `found` order. The file record, the chunks, the
  full-text rows, and the vector cascade all happen in the same order as a
  sequential run, so the chunk identifiers and the summary counts match.
- A progress event is emitted after each position, including a skipped file,
  so the count rises in file order and never passes a file that is not
  written yet.
- `extract.Walk` already returns lexical order; the pool does not sort again.

### Cancellation and shutdown

- The collector checks `ctx` before dispatching and before each write.
- A worker checks `ctx` before reading; `ReadFile` and `PDF.Pages` already
  stop on it.
- On cancel or a write error, the collector stops dispatching, closes the job
  channel, drains the results, and waits for the workers. Files written before
  the stop stay current; the rest keep their previous state, as today.
- A cancelled read returns the context error to the collector, which returns
  it through `finish`, not as a per-file problem.

### Test seams

- An unexported `readFile` field on `Indexer`, defaulting to the method, lets
  a test make a slow or failing reader. A test in the package sets it.
- The byte budget and the PDF slots are unexported run fields, zero meaning
  the defaults, so a test can lower them.
- A fake `pdftotext` script counts concurrent runs for the PDF-slot test.

## Risks / Trade-offs

- **Head-of-line delay.** A slow file at the front delays the writes and the
  progress after it. The readers keep working up to the window, and the total
  time is the slowest file plus the rest. Accepted: the result must stay
  ordered.
- **The budget covers the input, not every allocation.** The chunk strings and
  the PDF text add to the file bytes. The cost reserve and `MaxChunksPerFile`
  bound them; the benchmark checks the peak heap.
- **Two PDF extractions at once.** Each has a 4 GiB address-space limit. On a
  small machine the fixed two may still be too much; the benchmark decides
  whether the constant becomes one.
- **A slow writer idles the readers.** Writes are a single transaction per
  file and are much faster than reading; the window keeps the readers busy.
- **A file changes between `Walk` and `read`.** The record uses the size and
  modification time seen by `read`, as today.
- **A worker leak on cancel.** The collector closes the job channel and waits
  for every worker; a reader that is blocked on the budget or the PDF slot
  takes the context with it.

## Open Questions

None that change the specs or the approach. The exact budget, the reserve,
and the number of PDF slots are constants to confirm with the benchmark.
