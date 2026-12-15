# Spec Delta

## MODIFIED Requirements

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
