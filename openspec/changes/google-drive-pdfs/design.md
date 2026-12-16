# Design

## Context

See `proposal.md` for the motivation and
`specs/google-drive-pdfs/spec.md` for the required behavior.

The existing `google-docs-source` source already has the pieces this change
needs:

- The OAuth grant, `about.get`, the Drive REST client, the request limits,
  rate-limit handling, and the generated-name and atomic-write rules in
  `internal/gdocs`.
- The indexer reads local PDFs page by page with `pdftotext`, records page
  locators, and reports `no_text` for a scanned document.
- The `Google Docs` folder and its `.idxr-google.db` state, which stay
  unchanged.

The missing piece is a second managed folder with its own state, a Drive
listing for `application/pdf`, a raw download, and a command that runs both
passes.

## Goals / Non-Goals

**Goals**

- Copy the owned, non-trashed PDFs in Drive into a local `Drive PDFs` folder.
- A hidden state, an incremental sync, a dry run, and a removal rule limited to
  recorded files.
- Keep the Docs source and its state exactly as they are.
- Run Docs and PDFs independently, with one command and one report.
- No new OAuth scope, keyring entry, configuration key, dependency, or index
  schema.

**Non-Goals**

- PDFs shared with the user, shared drives, or PDFs owned by someone else.
- OCR for scanned PDFs; the indexer's `no_text` result is kept.
- Converting a PDF to Markdown, or adding a header to the PDF bytes.
- Mirroring the Drive folder tree locally; the local folder is flat.
- Sheets, Slides, Word files, or other Drive kinds.
- A large-sync confirmation or a first-sync size question.

## Decisions

### D1. A second managed folder with its own state

`Drive PDFs` is a top-level folder in the selected workspace, beside
`Google Docs`. It has its own `.idxr-drive-pdfs.db` and
`.idxr-drive-pdfs.lock`. The Docs folder, its state, and its file form are not
touched.

The local files are flat: `<title-slug>-<idhash>.pdf`. The Drive folder path is
recorded in the state only. This matches the flat Docs folder, keeps removal
and adoption simple, and leaves a mirror of Drive folders as a later change.

`Drive PDFs` joins the managed-source exception in `internal/session` and in
`corpus-indexing`, beside `Web` and `Google Docs`. The indexer reads the PDFs
and skips the hidden state, journal, lock, and temporary files.

### D2. A PDF listing and a raw download

The listing uses the same Drive client and grant:

```text
mimeType='application/pdf' and trashed=false and 'me' in owners
```

The fields add `size` and `md5Checksum` to the existing `id`, `name`,
`mimeType`, `modifiedTime`, `webViewLink`, `parents`, `trashed`, and
`ownedByMe`. A file of another MIME type, a trashed file, or a file not owned by
the user is skipped, as the Docs listing already checks.

A PDF is downloaded with `files.get` and `alt=media` into a hidden temporary
file in `Drive PDFs`. The download streams the bytes to that file, with a 256
MiB limit and a PDF-specific read timeout of 15 minutes, rather than the
two-minute timeout of a JSON answer. It computes the MD5 and the SHA-256 while
it writes. A listing whose `size` is already over the limit is skipped without a
download; an answer that goes over the limit removes the temporary file and is
reported with the 256 MiB message. The download is retried under the existing
rate-limit and server-error rules. The bytes are written unchanged: no Markdown
conversion, no header, no OCR.

### D3. The file form and names

The name is `fileName(title, id)` with `.pdf` instead of `.md`: a sanitized
slug, eight hexadecimal digits of the SHA-256 of the Drive ID, and the
extension. A title with no ASCII letter or digit uses `doc`. The name is flat
and unique to the Drive file. Only a generated name is written or removed.

The file is written through a hidden temporary file at mode 0600 and renamed
into place. The folder is created 0700. A state row whose file is not a
generated name is dropped without touching a file.

### D4. Incremental sync and adoption

The state records Drive's `md5Checksum` and `size`, the title, the modified
time, the local content hash, and the Drive folder path. A sync skips a PDF only
when the Drive md5, size, title, and folder path match the row and the local
file's SHA-256 matches the recorded hash.

A title change with the same bytes renames the matching local file to the new
generated name. A folder-path change updates the state and leaves the file. If
the bytes changed, the sync downloads and writes the target; when the name also
changed, it removes the old file after checking its hash. If the local file is
missing, the PDF is downloaded.

If a recorded local file's hash differs, the sync does not overwrite it. It
records that PDF as failed, keeps its file and row, and reports it until the
file is moved away; the next run then downloads it. If the PDF is gone from
Drive, the removal rule leaves the file and drops the row.

A failed download or write keeps the old file and row, records the error, and
lets the run continue. A lost state removes nothing. A generated local PDF is
adopted when its size and MD5 match the `md5Checksum` and `size` Drive reports,
without a download; the recorded content hash is SHA-256, used for the local
integrity check. A generated file whose size or MD5 differs is left and
reported, and the PDF is not overwritten.

### D5. Removals

A removal happens only after every listing page completed. For each recorded
row absent from the listing, the sync removes the local file only when its
content hash matches the row, and then drops the row. A file whose hash differs
is left alone and named; its row is dropped. A user file is never overwritten
or removed and is named once in the report. A failed or partial listing removes
nothing.

### D6. The command and the report

`google sync` runs the Docs pass, then the PDF pass, by default. `--no-pdfs`
skips the PDF pass and leaves the PDF folder, state, and files untouched. The
passes are independent:

- A failed PDF is a document failure: the command exits 0 and the `pdfs.failed`
  count rises.
- A whole-side failure, such as an unreadable PDF folder, state, or listing,
  exits 1. The other side still runs and its work is reported.
- `--dry-run` runs both passes and writes neither folder, state, lock, nor file.

`google status` reads both states without a connection. A damaged or newer PDF
state makes the status exit 1 with the same message as Docs, without changing
anything. The text form adds the PDF count and separate Docs and PDF sync and
error rows. The JSON form adds a `pdfs` object; the top-level `folder`,
`documents`, `last_sync`, and `last_error` keep their Docs meaning, and so do
the top-level sync counters. The sync document's `pdfs` object holds `listed`,
`downloaded`, `unchanged`, `removed`, and `failed`; the status document's holds
`count`, `last_sync`, and `last_error`.

### D7. The state, the account, and the lock

`.idxr-drive-pdfs.db` is a SQLite file with a `meta` table (schema version,
account, last sync, last error) and a `pdfs` table (ID, title, modified, md5,
size, parent, folder, file, content hash, synced time, status, error). It uses
the same version, damaged-state move, newer-state refusal, rollback-journal,
busy-timeout, lock, and mode-0600 rules as `internal/gdocs`.

The state records the account. Each sync reads the grant's account with
`about.get`; a grant or state of another account stops the run before a lock is
made or a file changed. The check is made read-only before the lock when no lock
exists and repeated after the lock, so a refusal leaves no hidden file. The
folder must be a real folder; a symbolic link or a file at the name is refused.
Document operations go through `os.Root`; the state and lock are opened by path
in the verified folder, as the other sources do.

### D8. Security and privacy

The PDF bytes are untrusted input. They are written only after a bounded
download, to a generated name, through a temporary file, and they are read by
the existing bounded PDF extractor. The tool does not parse or render them
itself. No API key, OAuth token, or other secret is written to the folder or the
state. There is no new scope, keyring entry, or configuration key.

The source copies only PDFs the user owns, as the Docs source does. A PDF shared
with the user is out of scope, so the privacy sentence stays one rule. No model
and no index is opened; the PDF pass sends nothing anywhere except the Drive
requests the grant already allows.

### D9. Failure isolation and limits

The rate-limit and retry rules are the existing Drive client's: 429, a 403 with
a rate-limit reason or `Retry-After`, and 5xx are retried with a bounded
backoff; any other 403 is that PDF's failure. A PDF over 256 MiB is reported and
skipped, and keeps its old copy. One failed PDF does not stop the run. The
existing five-in-a-row stop applies to PDF downloads that fail because Drive
does not answer; a failed listing page fails the PDF pass directly, as it does
for Docs.

A whole-side failure does not cancel the other side. The command combines the
two results and returns 1 if either side could not run; each side's summary and
problems are still printed.

## Risks / Trade-offs

- **A large first sync.** Default on means the next `google sync` may download
  many PDFs. `--dry-run` shows the count; `--no-pdfs` skips the pass; there is no
  large-sync question, matching the Docs source.
- **A scanned PDF has no text.** It is downloaded and indexed as `no_text`; OCR
  is a separate change.
- **Two states, two last syncs.** The status shows both, and the JSON groups
  them, instead of inventing one combined time.
- **A mirror of Drive folders is not kept.** The Drive folder path is in the
  state; a later change can mirror it without downloading again.
- **`corpus-indexing` was rebased after `postgres-source` archived.** Both
  modify the `Index location` requirement. The `postgres-source` change is
  archived first, and this change's delta now carries its `Three managed
  folders` scenario, so `Database` and `Drive PDFs` both survive. In the
  rebase, the `Two managed folders` and `Three managed folders` scenarios use
  `google sync --no-pdfs` where they mean Web, Google Docs, and Database, and
  the PDF scenario stays.
- **No live Drive in the default tests.** The fake Drive server extends to the
  PDF fields, and the state and command tests use it.

## Migration Plan

None for existing data. `Google Docs` and its state are unchanged. The first
`google sync` after upgrading creates `Drive PDFs` and its state, unless
`--no-pdfs` is given. A rollback is deleting the `Drive PDFs` folder and its
state; the Docs source keeps working. No configuration key or OAuth scope is
added or removed.

The `corpus-indexing` delta is rebased on the main spec after `postgres-source`
archived, so the managed-source requirement keeps every folder: the `Two
managed folders` and `Three managed folders` scenarios use `google sync
--no-pdfs` where they mean Web, Google Docs, and Database, and the PDF scenario
stays.

## Open Questions

- Shared PDFs, shared drives, and a mirror of the Drive folder tree are
  deferred.
- OCR for scanned PDFs is item 21 in the backlog, not part of this change.
- A `google pdfs` or `--only` selector is deferred; `--no-pdfs` is enough for
  the first version.

## Implementation Decisions

Decisions taken during apply where the artifacts left a choice open.

- **Shared code, not a copy.** `internal/gdocs` gained a `stateKind` (file,
  damaged prefix, label, version, schema), a generalized managed `folder`
  (name, generated-name form, tool entries), a `tree` for the Drive folder
  path, a `listKind` for the listing, and a streaming `drive.request` under
  `get`. The Docs paths use them with their old values; the Docs tests pass
  unchanged except where a message names the state kind.
- **The title's `.pdf` is not repeated.** A trailing `.pdf` (any case) is
  removed from the title before the slug, so `Q3 Report.pdf` is
  `q3-report-<hash>.pdf`, not `q3-report-pdf-<hash>.pdf`. The state keeps the
  full title.
- **"Unchanged" compares the local bytes with Drive.** A PDF is skipped when
  the local file still has the recorded SHA-256 and its own MD5 and size are
  the ones Drive lists, so a file is never trusted on the row alone.
- **An MD5 is required.** A Drive entry without an MD5 is reported and not
  downloaded: bytes that cannot be checked are not written. Drive gives one
  for every file with content, so this is a guard against a bad answer.
- **The write re-checks the name.** A new file is hard-linked into place, which
  fails if anything took the name during the download (a rename of a
  missing-link file system falls back to a last look and a rename). A
  replacement measures the target again and goes ahead only while it still
  has the recorded SHA-256. A renamed PDF's old file is measured again before
  it is removed.
- **A record that missed its last write is repaired.** A recorded file whose
  SHA-256 differs from the row, but whose size and MD5 are exactly Drive's, is
  recorded again with no download or write; otherwise a run stopped between
  the file and its row would fail that PDF until a person moved the file.
  State writes that follow a file change are not cancelled by an interrupt.
- **One timeout for a download.** The 15 minutes bound the whole download of
  one PDF, retries included, and running out is that PDF's failure.
- **Downloads are verified.** The MD5 and size of the bytes received must be
  Drive's, or the PDF fails with a content-mismatch reason and nothing is
  written. `acknowledgeAbuse` is never sent, so a file Drive flags as malware
  is a permission 403 and that PDF's failure.
- **Counts.** `PDFResult.Unchanged` includes renamed, moved, and adopted
  files and a download whose bytes equal the file; `Downloaded` counts files
  written. Every listed PDF is in exactly one of downloaded, unchanged, and
  failed.
- **A grant-wide failure stops both passes.** A refused grant, no grant, or a
  grant of another account is not one side's problem; the PDF pass does not
  run after the Docs pass fails that way; the spec delta says so. Every other
  Docs failure lets the PDF pass run. An interrupt stops the command at once.
- **Counts after a stop.** When a pass stops early (five PDFs in a row, an
  interrupt), `listed` can be larger than the sum of the other counts.
- **Output.** The sync prints one summary line per pass that ran. When a
  side fails, the other side's summary still goes to standard output and the
  command exits 1; with `--json`, `error` joins both failures. The status
  text keeps its ten-column labels and adds `pdf folder`, `pdfs`,
  `pdf sync`, and `pdf error`, so the existing Docs rows are byte-for-byte
  the same.
- **A rotated refresh token** received during the Docs pass is handed to the
  PDF pass in the same run, also when the keyring could not keep it.
- **The PDF folder is made only after the account checks.** A refusal of
  another account's grant or state never creates `Drive PDFs`, its state, or
  its lock.
- **Places.** `Drive PDFs` makes four places idxr writes inside a workspace;
  the "three commands" statements stay, since the PDF pass is part of
  `idxr google`.
- **Test seams.** `Options.DownloadTimeout` replaces the 15-minute timeout,
  and a test-only setter lowers the 256 MiB ceiling, as the existing
  `Wait`, `Now`, and `Transport` seams do.
