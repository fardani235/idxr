# google-drive-pdfs Specification

## Purpose

Keeps local copies of the PDF files a person owns in Google Drive, so the
indexer can read their pages and a question can cite them beside a note.

## Requirements

### Requirement: The managed folder and the state

PDFs SHALL be kept in a top-level `Drive PDFs` folder inside the selected
workspace's folder, created 0700, with a hidden `.idxr-drive-pdfs.db` state at
mode 0600 and a lock `.idxr-drive-pdfs.lock`. The state SHALL hold a schema
version, the account, the last sync, the last error, and one row per PDF with
its ID, title, modified time, md5, size, parent, Drive folder path, local file,
content hash, status, and error. A lock SHALL serialize writers; the indexer
SHALL skip the hidden state.

#### Scenario: The first PDF

- **WHEN** the first PDF is written
- **THEN** it is a file under `<workspace>/Drive PDFs`, and the state is hidden
  beside it

#### Scenario: A newer state

- **WHEN** the state records a version this build does not know
- **THEN** it is refused, named, and not changed

#### Scenario: A damaged state

- **WHEN** the state cannot be read
- **THEN** it is moved aside and reported, and a new state is made

#### Scenario: The indexer skips the state

- **WHEN** the workspace is indexed
- **THEN** the hidden state, its journal, its lock, and its temporary files are
  not read

#### Scenario: Another run is writing

- **WHEN** a second PDF sync starts while another holds the lock
- **THEN** the status is 1 and the message says another run is writing

### Requirement: The folder is a real folder

The `Drive PDFs` entry SHALL be a real folder: a symbolic link, a file of that
name, or any other non-folder SHALL be refused. Every file operation SHALL be
confined to it. A state row that names anything but a generated file name SHALL
be dropped without touching a file.

#### Scenario: A symbolic link

- **WHEN** `Drive PDFs` is a symbolic link
- **THEN** the run refuses it and writes nothing through the link

#### Scenario: A file at the name

- **WHEN** `Drive PDFs` is a regular file
- **THEN** the run refuses it and changes nothing

#### Scenario: An edited state row

- **WHEN** a state row names a file outside the generated names
- **THEN** the row is dropped and the named file is not touched

### Requirement: Only owned Google Drive PDFs are copied

Sync SHALL list `application/pdf` files that the user owns and that are not
trashed, with the existing read-only Drive grant. It SHALL skip a PDF shared
with the user, a PDF in a shared drive, a PDF owned by someone else, and every
other file kind. The copy SHALL be the PDF bytes, unchanged: no text conversion
and no OCR.

#### Scenario: An owned PDF

- **WHEN** an owned, non-trashed PDF is listed
- **THEN** it is downloaded

#### Scenario: A shared PDF

- **WHEN** a PDF is shared with the user but not owned by the user
- **THEN** it is not downloaded and is not in the state

#### Scenario: Another kind

- **WHEN** the file is a Google Doc, a Sheet, a Slide, or a Word file
- **THEN** it is skipped

### Requirement: The downloaded file form

Each PDF SHALL be written as one raw file, flat in `Drive PDFs`, named from a
sanitized title and eight hexadecimal digits of the Drive ID hash, with `.pdf`;
a title with no ASCII letter or digit SHALL use `doc`. The file SHALL be written
through a hidden temporary file at mode 0600 and renamed into place. The Drive
folder path SHALL be recorded in the state, not in the file.

#### Scenario: A file

- **WHEN** a PDF is downloaded
- **THEN** its local name is the sanitized title, the ID hash, and `.pdf`

#### Scenario: An unsafe title

- **WHEN** the title holds a path separator, a control character, or no ASCII
  letter or digit
- **THEN** the file name is sanitized, `doc` is used when nothing remains, and
  the name is still unique to the PDF

#### Scenario: A renamed PDF

- **WHEN** the title changes while the Drive ID stays
- **THEN** the local file is renamed to the new generated name, and the old name
  is gone

#### Scenario: The write is atomic

- **WHEN** a PDF is written
- **THEN** it appears through a hidden temporary file, mode 0600, renamed into
  place

### Requirement: A download is checked before it is written

The downloaded bytes SHALL match the MD5 Drive gives, and the size when given;
a PDF Drive gives no MD5 for SHALL be reported and not downloaded. The file
SHALL be put into place only while its name is still free, or still holds the
recorded file with its recorded hash.

#### Scenario: Bytes that are not Drive's

- **WHEN** the downloaded bytes do not match Drive's MD5 or size
- **THEN** nothing is written and the PDF is reported as failed

#### Scenario: No MD5

- **WHEN** Drive gives no MD5 for a PDF
- **THEN** it is not downloaded and is reported as failed

#### Scenario: A file takes the name during the download

- **WHEN** a file appears at the name, or the recorded file is changed, while
  the PDF downloads
- **THEN** that file is left as it is and the PDF is reported as failed

### Requirement: A record that missed its last write is repaired

When a recorded PDF's local bytes differ from the recorded hash but their size
and MD5 are exactly the ones Drive gives, as a run stopped between the file and
its record leaves them, the sync SHALL record the file again without a download
and without a write.

#### Scenario: The record missed the last write

- **WHEN** a recorded PDF's local bytes differ from the recorded hash and their
  size and MD5 are Drive's
- **THEN** the file is recorded again, nothing is downloaded or written, and
  the PDF is not failed

### Requirement: Sync is incremental

A sync SHALL skip a PDF only when Drive's md5, size, title, and Drive folder
path match the row and the local file matches its recorded hash. It SHALL
download a new or changed PDF, and write the file only when the bytes differ. A
title change with the same bytes SHALL rename the matching local file; a folder
path change SHALL update the state and leave the file. The state SHALL be
updated only after the file is written. A failed PDF SHALL keep its old file and
row.

#### Scenario: An unchanged PDF

- **WHEN** Drive's md5, size, title, and folder path and the local hash match the
  state
- **THEN** the PDF is not downloaded again

#### Scenario: A changed PDF

- **WHEN** Drive's md5 or size changed
- **THEN** the PDF is downloaded and the file is replaced when the bytes differ

#### Scenario: A renamed PDF

- **WHEN** the title changes while the Drive ID and bytes stay the same
- **THEN** the matching old file is renamed to the new generated name

#### Scenario: A moved PDF

- **WHEN** only the Drive folder path changes
- **THEN** the state records the new path and the local file is left as it is

#### Scenario: A missing local file

- **WHEN** the recorded local file is missing
- **THEN** the PDF is downloaded and written

#### Scenario: A failed download

- **WHEN** one PDF cannot be downloaded or written
- **THEN** its old file and row stay, the error is recorded, and the run
  continues

### Requirement: A locally changed file is not overwritten

When a recorded PDF's local bytes no longer match the recorded hash, the sync
SHALL NOT overwrite or remove the file. It SHALL record the PDF as failed with a
reason, keep its row and file, and report it. The next run SHALL repeat until
the file is moved away; after that the PDF is downloaded again. If the PDF is
gone from Drive, the removal rule leaves the file and drops the row.

#### Scenario: A locally changed file

- **WHEN** a recorded PDF's local bytes differ from the recorded hash
- **THEN** the file is left as it is, the PDF is recorded as failed, and the
  report names the file

#### Scenario: The file is moved away

- **WHEN** the changed file is moved away and the sync runs again
- **THEN** the PDF is downloaded and written

#### Scenario: The PDF is gone

- **WHEN** the PDF is gone from Drive and its local bytes differ
- **THEN** the file is left and named, and its row is dropped

### Requirement: A lost state adopts only a matching file

When the state is gone, a generated file whose size and MD5 match Drive's SHALL
be reused without a download. Any other generated-name file SHALL be left and
reported, and the PDF SHALL NOT be overwritten. No file is removed on that run.

#### Scenario: A matching file

- **WHEN** the state is gone and a generated file's size and MD5 match Drive's
- **THEN** the file is reused and its row is made again

#### Scenario: A file that does not match

- **WHEN** a generated file's size or MD5 differs from Drive's
- **THEN** the file is left and reported, and the PDF is not written

#### Scenario: No removal

- **WHEN** the state is gone and generated files remain
- **THEN** no generated file is removed on that run

### Requirement: Removals need a complete listing

A sync SHALL remove a recorded local PDF only when the PDF is gone from a
complete listing and the local file's hash matches the recorded hash. A failed
or partial listing SHALL remove no file. A local file whose hash differs SHALL
be left and named, and its row dropped.

#### Scenario: A deleted PDF

- **WHEN** a recorded PDF is trashed or deleted, and the listing completed
- **THEN** its local file is removed and its row is dropped

#### Scenario: A failed listing

- **WHEN** the listing fails
- **THEN** no local file is removed

#### Scenario: A partial listing

- **WHEN** the listing stops before its last page
- **THEN** no local file is removed

#### Scenario: A file that no longer matches

- **WHEN** a recorded PDF is gone and its local bytes differ from the recorded
  hash
- **THEN** the file is not removed, and it is named in the report

### Requirement: Only recorded files are replaced or removed

The tool SHALL write only a generated file name, and SHALL replace or remove a
recorded file only while its local bytes match the recorded hash. Any other file
in `Drive PDFs` SHALL be left and named once in the report.

#### Scenario: A user file

- **WHEN** `Drive PDFs` holds a file the state does not record
- **THEN** it is not removed or overwritten, and it is named once in the report

#### Scenario: A generated file with no row

- **WHEN** a generated-name file is in the folder and the state does not record
  it
- **THEN** no file is removed, and the file is named in the report

#### Scenario: A lost state removes nothing

- **WHEN** the state is gone and generated files remain
- **THEN** no generated file is removed on that run

### Requirement: One PDF does not stop the run

A rate limit SHALL be backed off, and a 403 SHALL be retried only when it names
a rate limit or carries `Retry-After`, as the existing Drive client does. A PDF
over 256 MiB, a failed download, a failed write, or a content mismatch SHALL be
reported and skipped, and the run SHALL continue. A too-large PDF SHALL keep its
old copy.

#### Scenario: A rate-limit 403

- **WHEN** Drive answers 403 with a rate-limit reason or `Retry-After`
- **THEN** the client waits and tries again within a bounded number of attempts

#### Scenario: A permission 403

- **WHEN** Drive answers 403 without a rate-limit reason
- **THEN** the PDF is reported as failed and is not retried

#### Scenario: A PDF too large

- **WHEN** a PDF is over 256 MiB
- **THEN** it is reported by name, its old copy is kept, and the other PDFs are
  written

#### Scenario: Another PDF after a failure

- **WHEN** one PDF fails
- **THEN** the next PDF is still downloaded

### Requirement: The folder belongs to one account

The state SHALL record the account the PDFs were copied from. A sync SHALL read
the account of the stored grant, and SHALL change nothing when that account, or
the account the state records, is not the configured account. A mismatched
folder SHALL be refused before a lock is made or a file is changed.

#### Scenario: A folder copied from another account

- **WHEN** a sync runs for an account other than the one the state records
- **THEN** it exits 1, names both accounts, and removes or writes no file

#### Scenario: A grant of another account

- **WHEN** the stored grant is for an account other than the configured one
- **THEN** it exits 1, names `idxr google setup`, and removes or writes no file

#### Scenario: No hidden file on refusal

- **WHEN** the refusal finds no lock file in the folder
- **THEN** no lock file is created

### Requirement: The PDF dry run writes nothing

`google sync --dry-run` SHALL list the PDF additions, updates, and removals and
SHALL create no `Drive PDFs` folder, state, lock, or file. It SHALL still list
the PDFs from Drive.

#### Scenario: A dry run

- **WHEN** the dry run finishes
- **THEN** the report lists what a real run would change and the folder is
  unchanged

#### Scenario: No folder yet

- **WHEN** the dry run runs on a workspace with no `Drive PDFs` folder
- **THEN** no folder is created

### Requirement: The Docs and PDF passes are independent

The Docs pass and the PDF pass SHALL run independently. `--no-pdfs` SHALL skip
the PDF pass and leave its folder, state, and files unchanged. A whole-side
failure SHALL exit 1 but SHALL NOT cancel the other side; a failed PDF SHALL NOT
fail the command. A missing grant, a grant Google refuses, or a grant of
another account is not one side's failure: it SHALL stop both passes.

#### Scenario: A PDF failure

- **WHEN** the PDF pass cannot run and the Docs pass succeeds
- **THEN** the command exits 1, reports the PDF failure, and keeps the Docs work

#### Scenario: A Docs failure

- **WHEN** the Docs pass cannot run and the PDF pass succeeds
- **THEN** the command exits 1, reports the Docs failure, and keeps the PDF work

#### Scenario: No PDFs this run

- **WHEN** `google sync --no-pdfs` runs
- **THEN** only the Docs pass runs, and the PDF folder, state, and files are
  unchanged

#### Scenario: A refused grant

- **WHEN** Google refuses the grant during the Docs pass
- **THEN** the PDF pass does not run, the command exits 1, and no folder is
  created or changed

#### Scenario: A failed PDF is not a failed command

- **WHEN** one PDF fails and the rest of the run succeeds
- **THEN** the command exits 0 and counts the failure in the PDF object
