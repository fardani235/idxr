# Tasks

## 1. The upgrade engine

- [x] 1.1 Add `Step`, `Plan`, `UpgradeError`, `NewerSchemaError`, and an ordered `migrations` registry that is empty in this build. Add a `Plan(from)` that handles the same version, a complete chain, a gap, a destructive step, and a newer version. Verify with a table test for each case.
- [x] 1.2 Implement `OpenUpgrade(ctx, path)`: open under the open lock, plan, release the open lock, take the write lock, plan again, then apply a non-destructive chain in one transaction that also writes the schema version, or rebuild on a destructive plan, or refuse a newer one. Verify with a real index and test steps: the file, chunk, and vector counts are unchanged after a step; a failing step leaves the old version and rows; a newer version is refused and the file is untouched; an upgrade waits for a writer and can be interrupted.
- [x] 1.3 Keep `Open` free of upgrades and make `OpenReadOnly` return the plan. Verify that `ask --no-index` on an older index refuses and writes nothing, and that the doctor can read the plan without writing.

## 2. Reason and disclosure

- [x] 2.1 Return the rebuild reason from `session.Open` as a string, pass it through the indexer and the summary, and replace the terminal's fixed note with the reason. Verify with a test index at an older schema and a test step.
- [x] 2.2 Report the passages embedded, the backend, and a remote address after a rebuild: in the terminal note, the `index` text form, the `index` document, and the doctor's upgrade-or-rebuild wording. Verify with a fake embedder and a remote backend, and that no note text or key reaches the output.

## 3. Maintenance

- [x] 3.1 Add `Store.Maintain(ctx)` with the full-text optimisation, `ANALYZE`, a `VACUUM` when free pages pass a tenth of the pages, and the index and vector sizes measured after it. Verify with a temporary index: the sizes, `Vacuumed`, and the full-text index still answering.
- [x] 3.2 Run maintenance after a settings rebuild, a schema rebuild, or at least 100 files read or removed. Add the summary fields and the `index` document keys, and the text line. Verify a rebuild run, a small run that does not maintain, and a removal run that compacts.

## 4. Documentation and verification

- [x] 4.1 Add the index lifecycle to `README.md`: an older index is upgraded or rebuilt, the reason and the re-embedding are reported, and maintenance reports the sizes. Update the doctor row and the limits.
- [x] 4.2 Run `gofmt -l .`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `openspec validate index-migrations-and-maintenance --strict`. Verify all pass.

## Workflow follow-up

- Archive the change after review and after the tasks are complete.
- The next schema change adds the first real step and raises the version. Do not invent a schema change in this one.
