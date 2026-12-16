# Proposal

## Why

A person keeps PDF files in Google Drive as well as Google Docs. `idxr google`
copies only `application/vnd.google-apps.document` files, so an uploaded PDF is
not in the folder, not in the index, and cannot be cited. The local index
already reads PDFs page by page with `pdftotext`, so the missing piece is the
Drive download and a second local source.

## What Changes

- `google sync` SHALL copy the owned, non-trashed PDF files in Drive by default,
  in addition to the Google Docs. `--no-pdfs` SHALL skip the PDF pass and leave
  the PDF folder, state, and files untouched.
- The PDFs SHALL be written as raw files into a top-level `Drive PDFs` folder in
  the selected workspace, with their own hidden state and lock. `Google Docs`
  and its state stay exactly as they are.
- Files SHALL be flat and named from the sanitized title and the Drive ID hash,
  with `.pdf`. The Drive folder path is recorded in the state, not in the file.
- Drive's `md5Checksum` and `size`, the title and Drive folder path, and the
  local content hash SHALL drive the incremental sync. A PDF over 256 MiB SHALL
  be reported and skipped, and its old copy kept.
- A recorded PDF SHALL be replaced or removed only while its local bytes match
  the recorded hash. A user file SHALL be left and reported. A lost state SHALL
  adopt a PDF when its size and MD5 match Drive's.
- The Docs pass and the PDF pass SHALL run independently. A failed PDF is one
  document's failure and the run continues; a whole-side failure exits 1 but
  does not cancel the other side.
- `google status` and the `google` JSON document SHALL add a `pdfs` object with
  the PDF counts and its last sync and last error. The existing `documents`,
  `last_sync`, and `last_error` keys keep their Docs meaning.
- `Drive PDFs` SHALL be a managed-source folder beside `Web` and `Google Docs`;
  the indexer reads its PDFs and skips the hidden state.
- The same OAuth grant is used. There is no new scope, keyring entry, or
  configuration key.

Out of scope: PDFs shared with the user, shared drives, PDFs owned by someone
else, OCR for scanned pages, converting PDFs to Markdown, mirroring the Drive
folder tree locally, and Sheets, Slides, or Word files.

## Capabilities

### New Capabilities

- `google-drive-pdfs`: the `Drive PDFs` folder and its state, the owned-PDF
  listing, the raw download and file form, the incremental sync, replacement
  and removal by content hash, adoption after a lost state, the account binding,
  the PDF failure rules, and the PDF side of the dry run.

### Modified Capabilities

- `google-docs-source`: `google sync` runs the Docs and PDF passes, takes
  `--no-pdfs`, and its dry run covers both; the JSON document and the status
  report gain the `pdfs` object; the existing Docs fields keep their meaning.
- `corpus-indexing`: the managed-source exception now covers the `Drive PDFs`
  folder beside `Web` and `Google Docs`.

## Impact

- `internal/gdocs`: the PDF listing, download, state, and sync, reusing the
  existing Drive client, OAuth grant, rate-limit rules, and generated names.
- `cmd/idxr/google.go`: the two passes, `--no-pdfs`, the combined result and
  error, the `pdfs` object in the JSON and status output, and the help and setup
  warning that say which files are copied.
- `cmd/idxr/main.go` and `cmd/idxr/web.go`: the "two places" statements become
  three, with `Drive PDFs` beside `Web` and `Google Docs`.
- `internal/session`: the managed-source comment and folder checks cover
  `Drive PDFs`.
- The README, `idxr google --help`, and the command help for `--no-pdfs`. The
  README tests and the `web` and `google` tests that assert the old "two places"
  text are updated.
- A new hidden state `.idxr-drive-pdfs.db` and lock `.idxr-drive-pdfs.lock`
  inside `Drive PDFs`. The Docs state schema does not change.
- Tests for the PDF listing, download, names, state, incremental sync,
  adoption, removals, size ceiling, account binding, dry run, `--no-pdfs`, the
  combined command, the JSON object, and the status report.
- No new dependency and no index schema change.
