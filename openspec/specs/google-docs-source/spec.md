# google-docs-source Specification

## Purpose

Keeps a local, searchable Markdown copy of the Google Docs a person owns, so a
question can cite a document beside a note.

## Requirements

### Requirement: The managed folder and the state

Exported documents SHALL be kept in a `Google Docs` folder inside the selected
workspace's folder and recorded in a hidden database there. The database SHALL
hold a schema version, the last sync, and the last error, and SHALL be mode 0600
in a folder created 0700. A lock SHALL serialize writers; a second writer SHALL
fail and say so. The indexer SHALL skip the hidden state.

#### Scenario: The first document

- **WHEN** the first document is written
- **THEN** it is a Markdown file under `<workspace>/Google Docs`, and the state
  is hidden beside it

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

- **WHEN** a second sync starts while another holds the lock
- **THEN** the status is 1 and the message says another run is writing

### Requirement: Setup takes a user-supplied OAuth client

`google setup` SHALL accept a Google OAuth client ID and client secret from the
user, run the consent flow for the `drive.readonly` scope, and store the refresh
token and the client secret in the operating system keyring. The client ID and
the account SHALL be recorded in the configuration through the normal atomic,
mode-0600 save. The tool SHALL NOT ship a client or a credential.

#### Scenario: A completed setup

- **WHEN** the consent completes
- **THEN** the refresh token and client secret are in the keyring, and the
  client ID and account are in the configuration file

#### Scenario: The secret stays out of the file

- **WHEN** setup writes the configuration
- **THEN** the file holds the client ID and account, and neither the client
  secret nor the refresh token

#### Scenario: The consent is refused

- **WHEN** the user refuses the consent
- **THEN** nothing is stored and the command exits 1

#### Scenario: The browser cannot be opened

- **WHEN** the operating system cannot start a browser
- **THEN** setup prints the authorization URL and keeps the listener open

#### Scenario: A remote terminal

- **WHEN** setup runs on a machine whose browser is elsewhere
- **THEN** the printed URL can be opened on the other machine

### Requirement: The consent is checked

Setup SHALL send an anti-forgery `state` and a PKCE challenge, check the
returned `state`, and ask for consent again when setup is re-run so a new
refresh token is issued. It SHALL refuse a redirect that does not match, and
such a redirect SHALL NOT end the wait. If the account query returns no email
address, setup SHALL fail and store nothing. Setup SHALL name the account that
consented and SHALL store the grant only after the user confirms it.

#### Scenario: A mismatched state

- **WHEN** the redirect carries a state that does not match
- **THEN** setup refuses it and stores nothing

#### Scenario: A second setup

- **WHEN** setup runs again
- **THEN** it asks for consent and stores a new refresh token

#### Scenario: No account email

- **WHEN** the account query returns no email address
- **THEN** setup fails, names the problem, and stores nothing

#### Scenario: Many redirects that do not match

- **WHEN** the listener receives any number of redirects that do not match
- **THEN** each is refused, and the matching redirect still completes the setup

#### Scenario: The account is not confirmed

- **WHEN** the user does not confirm the account that consented
- **THEN** nothing is stored and the command exits 1

### Requirement: Only owned Google Docs are copied

`google sync` SHALL copy the owned Drive PDFs separately, in the PDF pass. This
requirement is about the Docs copy: it SHALL list the Google Docs the user owns
and that are not trashed. It SHALL NOT export Sheets, Slides, PDFs, Word files,
shared documents, shared drives, comments, or suggestions as Docs. The Docs copy
SHALL be the exported text: images SHALL NOT be downloaded, and links SHALL NOT
be rewritten to local files.

#### Scenario: An owned document

- **WHEN** an owned, non-trashed Google Doc is listed
- **THEN** it is exported

#### Scenario: A shared document

- **WHEN** a document is shared with the user but not owned by the user
- **THEN** it is not exported and is not in the state

#### Scenario: Another kind

- **WHEN** the file is a Sheet, a Slide, a PDF, or a Word file
- **THEN** it is not exported as a Doc

#### Scenario: A PDF goes to the PDF pass

- **WHEN** the file is a PDF
- **THEN** the Docs pass skips it and the PDF pass copies it into `Drive PDFs`

#### Scenario: An image and a link

- **WHEN** the document holds an image and a link
- **THEN** the body is the exported text, no image file is written, and the
  link is left as exported

### Requirement: The exported file form

Each document SHALL be exported as Markdown and written as one file named from
a sanitized title and a short document ID, flat in the managed folder; a title
with no ASCII letter or digit SHALL use `doc`. The file SHALL start with the
title, the Drive link, and the Drive folder path, then the body. Each header
value SHALL be cleaned to one line and escaped so it cannot forge another
header line or a link. The file SHALL be written atomically at mode 0600.

#### Scenario: A header

- **WHEN** a document is written
- **THEN** its first lines name the title, the Drive link, and the Drive folder
  path, and the body follows

#### Scenario: An unsafe title

- **WHEN** the title holds a path separator, a control character, or no ASCII
  letter or digit
- **THEN** the file name is sanitized, `doc` is used when nothing remains, and
  the name is still unique to the document

#### Scenario: A header value cannot forge a line

- **WHEN** the title or folder path holds a line break or a control character
- **THEN** it is written on one escaped line and cannot start another header
  line or a link

#### Scenario: A renamed document

- **WHEN** the title changes while the ID stays
- **THEN** the new file is written, and the old file the state recorded is
  removed

#### Scenario: A document with several parents

- **WHEN** the document lists more than one parent
- **THEN** the path uses the first parent ID in sorted order, and a document in
  the root is written as `My Drive`

### Requirement: The folder is a real folder

The `Google Docs` entry SHALL be a real folder: a symbolic link, a file of that
name, or any other non-folder SHALL be refused. Every file operation SHALL be
confined to it. A state row that names anything but a generated file name SHALL
be dropped without touching a file.

#### Scenario: A symbolic link

- **WHEN** `Google Docs` is a symbolic link
- **THEN** the run refuses it and writes nothing through the link

#### Scenario: A file at the name

- **WHEN** `Google Docs` is a regular file
- **THEN** the run refuses it and changes nothing

#### Scenario: An edited state row

- **WHEN** a state row names a file outside the generated names
- **THEN** the row is dropped and the named file is not touched

### Requirement: Sync is incremental

A sync SHALL export a document when it is new, when its modified time, name, or
folder path changed, or when its local body differs from the recorded hash. It
SHALL keep an unchanged file and its row. It SHALL update the state only after
the file is written.

#### Scenario: An unchanged document

- **WHEN** the modified time and name are the same as the last sync
- **THEN** the file is not exported again

#### Scenario: A changed document

- **WHEN** the modified time changed
- **THEN** the file is exported again and replaced

#### Scenario: A hand-edited file

- **WHEN** a generated file was edited locally
- **THEN** it is exported again and replaced

#### Scenario: A failed document

- **WHEN** an export or a write fails
- **THEN** its file and row stay, and the error is recorded for the next run

### Requirement: Removals need a complete listing

A sync SHALL remove a recorded local file only when the document is gone,
trashed, or no longer owned, and only after the listing completed. A listing
that fails or does not complete SHALL remove no file. An answer that holds no
file list SHALL be a failed listing, not an empty one.

#### Scenario: A deleted document

- **WHEN** a document the state recorded is trashed or deleted, and the listing
  completed
- **THEN** its local file is removed and its row is dropped

#### Scenario: A failed listing

- **WHEN** the listing fails
- **THEN** no local file is removed

#### Scenario: A partial listing

- **WHEN** the listing stops before its last page
- **THEN** no local file is removed

#### Scenario: An answer that is not a listing

- **WHEN** Drive answers the listing with a document that holds no file list
- **THEN** the run fails and no local file is removed

### Requirement: One document does not stop the run

A rate limit SHALL be backed off; a 403 SHALL be retried only when it names a
rate limit or carries `Retry-After`. A document over the export size ceiling, a
failed export, or a failed write SHALL be reported and skipped, and the run
SHALL continue. A too-large document SHALL keep its old copy.

#### Scenario: A rate-limit 403

- **WHEN** Drive answers 403 with a rate-limit reason or `Retry-After`
- **THEN** the client waits and tries again within a bounded number of attempts

#### Scenario: A permission 403

- **WHEN** Drive answers 403 without a rate-limit reason
- **THEN** the document is reported as failed and is not retried

#### Scenario: A document too large

- **WHEN** the export fails because the document is over the size ceiling
- **THEN** it is reported by name, its old copy is kept, and the other documents
  are written

#### Scenario: A failed export

- **WHEN** one document's export fails
- **THEN** the run continues and the failure is in the state

### Requirement: The dry run writes nothing

`google sync --dry-run` SHALL list the additions, updates, and removals of both
the Docs and the PDF sources and SHALL create no `Google Docs` or `Drive PDFs`
folder, state, lock, or file.

#### Scenario: A dry run

- **WHEN** the dry run finishes
- **THEN** the report lists what a real run would change and the folders are
  unchanged

#### Scenario: No folder yet

- **WHEN** the dry run runs on a workspace with no managed folders
- **THEN** no folder is created

#### Scenario: Both sources

- **WHEN** the workspace holds Docs and has PDFs in Drive
- **THEN** the report counts the Docs and PDFs it would write, update, or remove,
  and neither folder is created or changed

### Requirement: The google commands

The tool SHALL provide `google setup`, `google sync`, and `google status`.
Setup SHALL need a terminal; sync and status SHALL run without one. Sync and
status SHALL take `--workspace` and `--json`; sync SHALL also take `--dry-run`
and `--no-pdfs`. Sync SHALL copy the owned Google Docs and the owned Drive PDFs
by default; `--no-pdfs` SHALL skip the PDF source. Setup SHALL take none of
them. The summary and status SHALL go to standard output, and progress and
problems to standard error.

#### Scenario: The commands run

- **WHEN** each command runs
- **THEN** it finishes without drawing a screen, except setup, and the summary
  or status is on standard output

#### Scenario: Setup takes no selection flag

- **WHEN** `google setup` is given `--workspace` or `--json`
- **THEN** the status is 2 and nothing is stored

#### Scenario: No setup

- **WHEN** sync or status runs before setup
- **THEN** it exits 1 and names `idxr google setup`

#### Scenario: No terminal for setup

- **WHEN** `google setup` runs without a terminal
- **THEN** it exits 2 and says the consent needs a terminal

### Requirement: A google run opens no index or model

`--folder` and a positional argument SHALL be usage errors, and `IDXR_FOLDER`
SHALL be ignored. Sync and status SHALL open neither the index nor a model and
SHALL not apply the egress refusal, because the source sends no note to a
model.

#### Scenario: A folder or a positional argument

- **WHEN** `google` is given `--folder` or a positional argument
- **THEN** the status is 2 and nothing runs

#### Scenario: An unconfirmed remote model

- **WHEN** the workspace uses a remote model whose egress was not confirmed
- **THEN** `google sync` runs, because the source sends no note to a model

#### Scenario: No index is touched

- **WHEN** `google sync` completes
- **THEN** no index file was created or changed

#### Scenario: An unknown workspace

- **WHEN** `--workspace` names a workspace that does not exist
- **THEN** the status is 1 and the message names `idxr workspace list`

### Requirement: The google JSON document

Every `--json` document SHALL carry `version`, `command`, `action`, `ok`,
`folder`, `problems`, and `error`. A sync document SHALL add `listed`,
`exported`, `unchanged`, `removed`, `failed`, and `dry_run`, and a `pdfs` object
with `listed`, `downloaded`, `unchanged`, `removed`, and `failed`. A status
document SHALL add `account`, `documents`, `last_sync`, `last_error`, and a
`pdfs` object with `count`, `last_sync`, and `last_error`.

#### Scenario: A status document

- **WHEN** `google status --json` runs
- **THEN** the document holds `account`, `documents`, `last_sync`, `last_error`,
  a `pdfs` object with its count and last result, and the shared keys

#### Scenario: A sync document

- **WHEN** `google sync --json` runs
- **THEN** the document holds the Docs keys, the `pdfs` object with its counts,
  and the shared keys

#### Scenario: No PDFs this run

- **WHEN** `google sync --no-pdfs --json` runs
- **THEN** the `pdfs` object holds zero counts and the PDF folder is unchanged

### Requirement: The status report

`google status` SHALL print the account, the Docs count, the PDF count, the last
Docs sync and error, and the last PDF sync and error. Before the first sync it
SHALL print zero counts, create no folder, state, or lock, and exit 0.

#### Scenario: Status before the first sync

- **WHEN** `google status` runs on a workspace with no state
- **THEN** it prints zero counts, creates nothing, and exits 0

#### Scenario: Status with documents

- **WHEN** `google status` runs after a Docs sync
- **THEN** it names the account, the Docs count, the last Docs sync, and the
  last Docs error

#### Scenario: Status with documents and PDFs

- **WHEN** `google status` runs after a sync of both sources
- **THEN** it names the account, the Docs and PDF counts, and the last sync and
  last error of each source

#### Scenario: PDFs never synced

- **WHEN** the Docs have synced and no PDF state exists
- **THEN** the PDF count is zero, its last sync says never, and its last error
  says none

#### Scenario: A damaged PDF state

- **WHEN** the PDF state cannot be read
- **THEN** the status exits 1, names the damage and the next sync, and changes
  nothing

#### Scenario: A newer PDF state

- **WHEN** the PDF state records a version this build does not know
- **THEN** the status exits 1, names the newer state, and leaves it alone

### Requirement: Only recorded files are removed

The tool SHALL remove only a file the state recorded, and SHALL write only a
file whose name it generated. It SHALL replace or remove a recorded file only
while the file's header names the recorded document. It SHALL leave and report
any other file in the managed folder.

#### Scenario: A user file

- **WHEN** the managed folder holds a note the user wrote
- **THEN** it is not removed or overwritten, and is named once in the report

#### Scenario: A lost state

- **WHEN** the state is gone and generated files remain
- **THEN** no generated file is removed on that run

#### Scenario: A recorded file that no longer names its document

- **WHEN** a state row names a file of the generated form whose header does not
  name the row's document
- **THEN** the file is not replaced or removed, and it is named in the report

### Requirement: The folder belongs to one account

The state SHALL record the account the documents were copied from. A sync
SHALL read the account of the stored grant, and SHALL change nothing when that
account, or the account the state records, is not the configured account.

#### Scenario: A folder copied from another account

- **WHEN** a sync runs for an account other than the one the state records
- **THEN** it exits 1, names both accounts, and removes or writes no file

#### Scenario: A grant of another account

- **WHEN** the stored grant is for an account other than the configured one
- **THEN** it exits 1, names `idxr google setup`, and removes or writes no file

### Requirement: The setup names the unverified app

Setup SHALL warn that the client must be an External OAuth app published to
production, that an unverified app shows a warning and is subject to Google's
restricted-scope policy, that a Testing app's refresh token expires after seven
days, that the grant can read all of Drive, and that the target is a personal
account; a Workspace administrator may block it.

#### Scenario: The warning

- **WHEN** setup asks for the client
- **THEN** it names the External app, the warning, the restricted scope, the
  Testing-app expiry, and the full-Drive read

#### Scenario: A Workspace account

- **WHEN** the account is a Google Workspace account
- **THEN** setup warns that an administrator may block the app

### Requirement: The grant is never shown

The client secret and the refresh token SHALL NOT appear in standard output,
standard error, an error message, or the configuration file.

#### Scenario: A token-endpoint failure

- **WHEN** the token exchange fails
- **THEN** the message carries no client secret and no refresh token

#### Scenario: A refresh failure

- **WHEN** the refresh token is refused
- **THEN** the message names `idxr google setup` and carries no token

#### Scenario: A damaged state

- **WHEN** the state is moved aside
- **THEN** the message carries no token
