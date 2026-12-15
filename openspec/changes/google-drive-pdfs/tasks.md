# Tasks

## 1. The Drive listing and download

- [ ] 1.1 Extend the Drive listing used by the Google source with `application/pdf`, `size`, and `md5Checksum`, keeping the owned, non-trashed, owned-by-me checks. Add a streamed PDF download with `alt=media` into a hidden temporary file under a 256 MiB cap and a PDF-specific 15-minute read timeout, computing MD5 and SHA-256 while writing, with a 256 MiB too-large message; keep the existing rate-limit, retry, and 403 rules. Extend the fake Drive server with the PDF fields and the `alt=media` download. Verify the PDF query, fields, pagination, bytes, cap, timeout, MD5 and SHA-256, too-large message, the 403 split, retry, and the shared, trashed, and non-PDF skips.

## 2. The PDF folder, state, and names

- [ ] 2.1 Add the top-level `Drive PDFs` folder and `.idxr-drive-pdfs.db` with a `meta` table (schema version, account, last sync, last error) and a `pdfs` table (ID, title, modified, md5, size, parent, folder, file, content hash, synced time, status, error). Add the lock, rollback journal, busy timeout, mode 0600 in a folder created 0700, a damaged state moved aside and reported, a newer state refused, a real-folder refusal for a symbolic link or file, and every file operation confined through `os.Root`. Verify the modes, refusals, version, repairs, lock, and that the indexer skips the hidden state.
- [ ] 2.2 Add the PDF file name and write: a sanitized title, the eight-digit ID hash, `.pdf`, `doc` when no ASCII title remains, a generated-name check, a hidden temporary file at mode 0600 renamed into place, and a state row whose file is outside the generated names dropped without touching a file. Verify a user file is left and named once, an unsafe title, a collision-free name, and an edited state row.

## 3. The PDF sync

- [ ] 3.1 Add the incremental PDF sync: skip only when Drive's md5, size, title, and folder path and the local hash match; download a changed PDF and rewrite only when the bytes differ; rename a matching local file when only the title changed; update the state when only the folder path changed; download a missing file; update the state after the file; keep a failed PDF's old file and row; leave a locally changed file untouched and record the PDF as failed until the file is moved away; adopt a generated file after a lost state when its size and MD5 match Drive's; leave a non-matching generated file and report it; keep an old copy when a PDF is over the cap. Verify unchanged, changed, renamed, moved, missing, locally changed, moved-away, failed download, failed write, lost-state adoption, non-matching lost-state file, over-cap old copy, and no removal on a lost state.
- [ ] 3.2 Add removals: only after a complete listing, only for a recorded PDF whose local hash matches, a user file left and named once, a locally changed file left and named with its row dropped, and no removal on a failed or partial listing. Verify each, including that a generated file with no row is left and named once and that no file is removed on a lost state.
- [ ] 3.3 Add the account binding: record the account, read the grant's account, check the state read-only before the lock when no lock exists and again after it, refuse a mismatch naming both accounts, and leave no lock or hidden file on refusal. Verify another account in the grant, another account in the state, the account case, and the no-lock case.

## 4. The command and report

- [ ] 4.1 Add the second pass to `google sync`: Docs first, PDFs second, `--no-pdfs` to skip the PDF pass, `--dry-run` covering both, and no folder, state, lock, or file from a dry run. Refuse `--no-pdfs` on `setup` and `status`, and keep it on `sync` only. Run the passes independently, combine the results, and exit 1 when a side could not run while keeping and reporting the other side. Verify a PDF failure, a Docs failure, `--no-pdfs` leaving the PDF folder, state, and files unchanged, the usage refusals, a dry run, the exit statuses, and a PDF failure that still exits 0.
- [ ] 4.2 Add the `pdfs` object to the sync and status JSON and the PDF rows to the text status: sync `listed`, `downloaded`, `unchanged`, `removed`, `failed`; status `count`, `last_sync`, `last_error`; text Docs and PDF sync and error rows. Keep `folder`, the top-level sync counters, `documents`, `last_sync`, and `last_error` as the Docs values. Verify the JSON documents, the text status, a status before the first PDF sync, a damaged PDF state, a newer PDF state, and `--no-pdfs --json` with zero PDF counts and an unchanged PDF folder.

## 5. Documentation and folder rules

- [ ] 5.1 Update `internal/session` and the managed-source comment and check for the `Drive PDFs` folder, and update the `corpus-indexing` managed-folder delta. Verify a workspace holding `Web`, `Google Docs`, and `Drive PDFs` is accepted and the indexer reads the PDFs and skips their state.
- [ ] 5.2 Update the README and `idxr google --help`: the default PDF pass, `--no-pdfs`, the `Drive PDFs` folder and state, the file form, incremental sync, removals, the size cap, the status and JSON `pdfs` object, the owned-only rule, and that PDFs are downloaded and quoted in place. Correct the "two places" claims in `cmd/idxr/main.go`, `cmd/idxr/web.go`, `cmd/idxr/google.go`, `README.md`, and the assertions in `cmd/idxr/web_test.go:866` and `cmd/idxr/google_test.go:1171-1175,1262`; the setup warning and help must say that owned PDFs are copied too. Add the storage-table row and the command help. Also verify no new OAuth scope, keyring entry, configuration key, dependency, or index schema is added. Verify the documented commands run as written and the README tests pass.

## 6. Integration checks

- [ ] 6.1 Run `gofmt -l cmd internal`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/gdocs ./cmd/idxr ./internal/session`. Verify all pass.
- [ ] 6.2 Run `openspec validate google-drive-pdfs --strict`, `openspec validate --all --strict`, and `openspec validate --archived --strict`. Verify all pass.

## Workflow follow-up

- Review the change before implementation.
- Archive `postgres-source` first, then rebase this change's `corpus-indexing` delta on the new main spec, so `Database` and `Drive PDFs` both survive. In the rebase, use `google sync --no-pdfs` in the existing `Two managed folders` and `Three managed folders` scenarios where they mean Web, Google Docs, and Database, and keep the PDF scenario, then run `openspec validate google-drive-pdfs --strict` again.
- Apply the change, then archive it after review and verification.
