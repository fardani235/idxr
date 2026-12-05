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
  (Changed in implementation: the collector charges the budget, in file
  order, before it dispatches a file, and waits for results with `ctx`. See
  Implementation notes.)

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
- A worker checks `ctx` before reading. `PDF.Pages` stops on it. `ReadFile`,
  the Markdown parser, and the chunker take no context, so a read already in
  progress finishes; the collector waits for the readers in flight. The delay
  is bounded by the kind limits and the reader count, as it was for the
  one-file loop.
- On cancel or a write error, the collector stops dispatching, closes the job
  channel, drains the results, and waits for the workers. Files written before
  the stop stay current; the rest keep their previous state, as today.
- A cancelled read that saw the context, such as a PDF extraction, returns the
  context error to the collector. A Markdown read that did not sees the cancel
  only when it returns, and the collector returns before that file's write.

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

## Implementation notes

Decisions taken while applying the change, recorded for review.

1. **The collector charges the budget, not the readers.** Readers taking the
   budget themselves can deadlock. They take it in whatever order they start,
   so a later file can hold the budget while it waits to be written, and the
   earlier file it waits behind cannot get the budget to be read. The
   collector now charges each file in `found` order before it hands the file
   to a reader, and gives the charge back after the write. The file at the
   write position always fits once everything before it is written, because
   no cost is above the budget, so the run always makes progress. Only the
   collector touches the budget, so it is a plain counter with no lock. The
   collector waits for results with `ctx`, so a cancel still ends the wait.
2. **The window is the reader count.** At most `workers` files are dispatched
   and not yet written. The job and result channels each hold one window, so
   no send blocks, and on shutdown the readers drain without the collector.
3. **Costs.** `allow = min(kind limit, walk size + 1 MiB)` is the most bytes a
   reader may read. Each cost is an upper bound on what the file holds at any
   moment from the start of its read until its write (see notes 10 and 11 for
   how that is kept true and tested):
   - Markdown: `2 × allow` (its bytes and its text; the chunk text is
     substrings of the text), plus `MaxHeadingBytesPerFile` (16 MiB) for the
     heading paths, plus the records: `chunkReserve` (about 16 MB: 50,001
     chunk records, counted three times because their slice grows by copying)
     and `markdownReserve` (about 24 MB: the sections and the parser's heading
     records, with their heading paths, the code language labels, and the
     code block list).
   - PDF: `allow + max(allow, MaxOutput)`, plus `chunkReserve` and
     `pdfReserve` (about 4 MB: the page list and the empty page numbers).
     `MaxOutput` (64 MiB by default) is the extracted text, which can reach
     the output limit whatever the file size. The text exists only after the
     bytes are read, and a file that grew takes a second buffer while it is
     read (note 4), so the larger of the two is charged. A PDF above 64 MiB
     is therefore charged twice its size. One above about 126 MiB costs more
     than the whole budget; above about 100 MiB it can be the only file
     charged, because the next file costs about 55 MiB.
   - A cost above the budget is charged the whole budget.
   A small Markdown file therefore costs about 55 MiB and a small PDF about
   83 MiB, so at most four Markdown files or three PDFs are in flight under
   the 256 MiB budget, whatever the core count. Real notes hold far less (see
   Benchmark); the charge is a worst-case bound, not an estimate.
4. **A file that grows stays within its charge.** The reader reads at most
   `allow` bytes, into one buffer of the size the opened file reports. A
   file that holds more than that size, because something is appending to
   it or the file system reports a size that is too small, is read into a
   second buffer of `allow`, which the charge covers. A file that holds more
   than `allow`, so one that grew by more than 1 MiB since the walk, is
   recorded as unreadable ("changed while the folder was indexed"). An
   unreadable file is retried, so the next run reads it in full. Without
   this, a file that grew could be read up to its kind's limit against a
   much smaller charge. A file above its kind's limit is still reported as
   too large. A folder that does not change during the run indexes exactly
   as it would sequentially. Known limit: on a file system that reports a
   size of zero for a file of more than 1 MiB, that file is reported as
   changed on every run and not indexed.
5. **PDF extraction copies are bounded by the slots, not the budget.** A
   reader holds its PDF slot for the whole of `PDFExtractor.Pages`: while
   `pdftotext` runs and while its output is turned into text. In that time
   it holds the output buffer, which grows by copying (the old and the new
   buffer together reach about 2.25 times `MaxOutput`), and then the buffer
   and the text (the same). That is about 144 MiB for one run and 288 MiB
   for the two slots. This is the one part of a read that the charge does
   not cover; it is a fixed constant, not one that grows with the folder or
   the core count. The text is built in one allocation of its exact length
   (`cleanText`), so nothing of the extraction is left once the slot is
   released, and everything a PDF holds from then on is covered by its
   charge (note 10).
6. **Heading paths are bounded per file (found in review).** An independent
   review found that a crafted Markdown file held about 20 times its first
   charge. The file was under 500 KB: about 49,000 one-line sections, within
   the chunk limit, under two headings of long four-byte characters. Every
   chunk carried its own copy of a heading path of about 1.6 KB, so about
   94 MB was retained. With one such file per reader in flight, memory grew
   with the core count, not with the budget. The sequential loop had the same
   per-file cost, but held only one file at a time. Fixes:
   - `chunk.MarkdownLimit` builds the heading path once per section and shares
     it among the section's chunks. The index content is unchanged.
   - `MaxHeadingBytesPerFile` (16 MiB) bounds the sum of the section heading
     paths of one file. It is checked after parsing and before any chunk is
     built, without allocating. A file over it is refused as too large, and
     the reason names the limit, like the chunk limit. Ordinary documents are
     far below it: reaching it takes 50,000 sections with 335-byte heading
     paths.
   - The Markdown cost includes the heading bound, the parser's heading
     records, and the chunk records (note 3).
   A test measures the live heap a read leaves for a crafted file within the
   bound (16.3 MB against about 58.6 MB charged) and checks that a file past
   it is refused. Removing the check makes the test fail.
7. **Withdrawn: "transient memory is outside the budget".** This note first
   said that tables built during a read (line starts, slice growth) were not
   part of what the budget bounds. That was wrong, and note 10 replaces it. A
   table lives while its file is charged, and several readers build theirs
   at once, so the budget has to cover it.
8. **Test seams.** The unexported fields `readFile`, `readers`, `readBudget`,
   and `pdfSlots` on `Indexer` (zero means the default) let a test add a slow
   or failing reader, compare one reader with several, and lower the bounds.
   The real reader takes the PDF slot channel as an argument, so the slots
   are per run and a test can call `read` directly.
9. **Write errors** come back from the pool marked as write errors, and `Run`
   returns them without `finish`, as before. A read error and a cancel go
   through `finish`, as before.

10. **The charge covers the whole read (bug fix).** Reported after the first
    review: the charge covered each file's bytes, copies, and records, but
    not two tables the chunker built while a file was charged.
    `chunk.windows` kept the byte offset of every character of a section or
    page, eight bytes per byte of text, and `chunk.lineStarts` kept the
    start of every line. For a PDF the two slots did not help, because the
    slot is released before the page is chunked. Measured on the old code
    with the test below:

    | File | Held | Charged |
    |---|---|---|
    | 16 MiB note, one section of words | 151 MB | 89 MB |
    | 16 MiB note, short lines only | 230 MB | 89 MB |
    | PDF, one page of 60 MiB of text | 568 MB | 88 MB |

    With three such PDFs in flight that is about 1.7 GB against a stated
    256 MiB. Decision: remove the tables instead of charging for them. A
    charge of sixteen times the text would make every large file run alone
    and every small file cost several times more, for memory that is not
    needed.
    - `chunk.windows` produces the parts one at a time from two positions
      that walk the text, one for the start of a part and one for its end.
      `chunk.lineCursor` counts newlines forward from the last offset asked.
      Neither keeps anything per character or per line. The chunks are
      identical: the old code is kept in the tests as the reference and
      compared on several thousand random texts, including invalid UTF-8,
      and on whole documents.
    - Checking every other allocation of a read against the charge found
      four more of the same kind, fixed here because the claim is false
      without them:
      - The Markdown parser kept a record per fenced code block, without a
        bound, and copied the records into their sections. Each section's
        blocks are now a part of one shared list, the sections are
        allocated once, and `MaxCodeBlocksPerFile` (50,000) bounds the list.
        A file past it is refused as too large, and the reason names the
        limit.
      - The PDF page list costs sixteen bytes per page whatever the page
        holds, and it is held after the slot is released. Output of nothing
        but page breaks would be a list of about 1 GB. `extract.MaxPDFPages`
        (100,000) is checked before the list is built. A document past it is
        refused as too large. `Page`, which the source view uses, is not
        affected.
      - Replacing invalid bytes could make the extracted text up to twice
        `MaxOutput`. The limit is now applied to the text that is returned.
      - `ReadFile` read through a buffer that grows by copying. It now reads
        into one buffer of the file's size (note 4), and `read` no longer
        makes a second copy of a Markdown file to look for a NUL byte.
    - A second independent review, asked to find an input that breaks the
      charge, confirmed that the chunks are unchanged and found two more
      inputs, both measured and both fixed:
      - PDF output with a few invalid bytes was rebuilt by the standard
        library in a buffer that grows by a quarter, and the text kept that
        spare capacity until the write: 94 MB held against 88 MB charged.
        `cleanText` now counts the length first and builds the text in one
        allocation of exactly that length. It gives the same text; a test
        compares it with the standard library on random bytes.
      - A heading path clipped to 500 characters was a part of the longer
        joined string, which stayed in memory behind it: about 4 KB held for
        2 KB counted, with titles of four-byte characters. `Section.Path`
        now copies a clipped path, and `headingBytes` counts what the
        allocator adds when it rounds a string up (an eighth and 16 bytes).
      The review also showed that a first version of the read buffer, which
      refused any file that held more than its reported size, would never
      index files on a file system that reports a size that is too small;
      note 4 describes the buffer as it is now. And it showed that the page
      limit let through one page more when text follows the last page break;
      that text is now counted.
    - `TestReadStaysWithinItsCharge` measures the most live heap a read holds
      (the collector runs almost without pause, and the live heap of every
      collection is sampled) for files built to hold the most, and requires
      it to be within the charge:

      | File | Held | Charged |
      |---|---|---|
      | 16 MiB note, one section of words | 19 MB | 89 MB |
      | 16 MiB note, short lines only | 19 MB | 89 MB |
      | 16 MiB note, multi-byte text | 18 MB | 89 MB |
      | Note with 49,995 sections, each with a labelled code block | 23 MB | 60 MB |
      | Note with 48,510 sections under long four-byte headings | 36 MB | 59 MB |
      | PDF, one page of 60 MiB of text | 71 MB | 88 MB |
      | PDF, 61 MiB of text rebuilt after invalid bytes | 72 MB | 88 MB |
      | PDF, 100,000 pages and 50,000 chunks | 15 MB | 88 MB |

      With the old chunker put back, the test fails on every run with the
      numbers of the first table, and with the standard library's text
      repair put back it fails on the rebuilt PDF. The measurement can only
      err toward passing: it sees the live heap at the end of each
      collection, so a state that lasts less than a collection can be
      missed. The causes are therefore also pinned by tests that do not
      depend on timing: chunking 8 MiB of text allocates 2.5 MB in all
      (`TestChunkingDoesNotAllocateByTextSize`), the text of a PDF is one
      allocation of its length (`TestCleanText`), a clipped path holds only
      itself (`TestClippedPathHoldsOnlyItself`), the parser allocates by its
      sections (`TestParseMarkdownAllocation`), and a file is read into one
      buffer of its size (`TestReadSized`).
    - Trade-off: the honest records reserve is larger than the first one, so
      four Markdown files are in flight at most, not seven. On this machine
      the reader count (four) and the budget both allow four; see Benchmark. A
      PDF above 64 MiB is charged more than before (note 3).
    - New refusals (code blocks, PDF pages) apply to a run with one reader
      too, so the index still matches a sequential run. Ordinary documents
      are far from both limits.

11. **The parser's heading records are charged (review).** The parser keeps a
    `heading` record for every heading (`heads`) while it builds the sections.
    The list is bounded by the heading limit, but `markdownReserve` counted
    only the sections, not those records. The reserve now adds
    `(MaxChunksPerFile+2)*sectionBytes` for them; a `Section` is larger than a
    `heading`, so one term covers the list and the copy its slice makes when it
    grows. No test measured a breach, because the other reserves had room. The
    charge was still not an upper bound by construction, which is what the
    spec asks. `TestReadCost` pins the heading-record term, and the tables
    above use the new totals.

## Benchmark

`go test ./internal/index -run '^$' -bench IndexPDFFolder -benchtime 3x
-count 4`, on an Intel i7-6600U (2 cores, 4 threads, `GOMAXPROCS` 4), Linux,
poppler `pdftotext`. The folder has 24 generated PDFs of 40 text pages each
and 60 Markdown notes of about 23 KB, indexed from scratch without embedding.
The table is the run after the fix of note 10; each time is the median of
four runs. The machine was shared with other work in every run (load average
7 to 9 in this one), so single runs vary by up to 2× and the one-reader row
suffers most. Earlier runs gave the same ordering: 2.96 s, 1.97 s, and 2.10 s
for one reader, the default, and four slots under light load, before note 10.

| Readers | PDF slots | Wall time (median) | Peak live heap | pdftotext runs | Most at once |
|---|---|---|---|---|---|
| 1 | 2 | 4.21 s | 3.5 MiB | 24 | 1 |
| 4 | 1 | 3.22 s | 3.4 MiB | 24 | 1 |
| 4 | 2 (default) | 1.95 s | 3.3 MiB | 24 | 2 |
| 4 | 4 | 2.35 s | 3.6 MiB | 24 | 3 |

- The default is the fastest configuration in every run, about 1.5× faster
  than one reader under light load and about 2× under heavy load. Its time
  did not change with the fix of note 10 (1.97 s before, 1.95 s after). The
  run count is the same in every configuration: each PDF is extracted once.
- Four slots are no faster than two. With four slots, at most three ran at
  once, because the byte budget fits three PDF charges. **`pdfSlots` stays
  2.**
- One slot with four readers is slower than the default. PDF extraction is
  the bottleneck, so the slot bound is what matters for PDF-heavy folders.
- The peak live heap is under 4 MiB in every configuration (about 6 MiB
  before note 10), far below the budget. Real files hold much less than
  their worst-case charge. **`readBudget` stays 256 MiB.**

## Verification

All passed on the final code, after the fixes of notes 10 and 11: `gofmt -l .`,
`go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`,
`IDXR_E2E=1 go test ./cmd/idxr`, `go test -race ./internal/index
./internal/chunk ./internal/extract`, the fuzz targets
`FuzzMarkdownLocators` and `FuzzParseMarkdown`, and `openspec validate
parallel-indexing --strict`. The pool tests ran ten times in a row under
`-race` before note 10.

Mutation checks, each of which makes a test fail: removing the heading
bound; removing the heading-record charge; letting the PDF slot ignore the
context; sending a write error through `finish`; putting the old chunker
back; building the PDF text with the standard library; not copying a clipped
heading path; not counting the text after the last page break.

In this environment, the end-to-end test needs `TMUX_TMPDIR` set to a short
directory, because the session's long `TMPDIR` makes the tmux socket path go
over the Unix socket length limit. That comes from the environment, not from
this change.
