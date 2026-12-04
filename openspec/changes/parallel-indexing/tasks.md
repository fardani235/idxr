# Tasks

## 1. The reader pool and the ordered collector

- [ ] 1.1 Replace the per-file loop in `Indexer.Run` with a reader pool and a collector: dispatch at most `min(GOMAXPROCS, todo)` files, consume results in `found` order, write through `writeFile`, and count `Indexed` and `Unchanged` in the collector. Verify the index is identical to a sequential run (files, chunk text and order, summary counts) and that progress is in file order.
- [ ] 1.2 Keep cancellation and write errors as they are: a cancel stops dispatching and reading, writes that finished stay, and the run ends through `finish`; a write error is returned. Verify an interrupted run keeps the previous index and the files written before the cancel.

## 2. The bounds

- [ ] 2.1 Add the byte budget: acquire before `read`, release after the write, charge a file larger than the budget the whole budget, and wait with `ctx`. Add the PDF slot semaphore around `PDF.Pages`. Verify with a fake reader that in-flight bytes and PDF runs stay within the fixed bounds, and that one file larger than the budget runs alone.
- [ ] 2.2 Add the unexported test seams (`readFile`, the budget, and the PDF slots) and cover a slow reader, a failing reader, and a fake `pdftotext` script.

## 3. Evidence

- [ ] 3.1 Benchmark a folder of Markdown and PDFs at one reader and at the machine's count: wall time, peak heap, and the number of `pdftotext` runs. Record the numbers in `design.md` and set the constants from them.
- [ ] 3.2 Add the tests to the package: the same index as a sequential run, progress order, the two bounds, cancellation, and a `-race` run.

## 4. Verification

- [ ] 4.1 Run `gofmt -l .`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, `go test -race ./internal/index`, and `openspec validate parallel-indexing --strict`. Verify all pass.

## Workflow follow-up

- Archive the change after review and after the tasks are complete.
- The next change is W2.10, token budgeting. Do not add parallel embedding, a setting for the readers, or a schema change here.
