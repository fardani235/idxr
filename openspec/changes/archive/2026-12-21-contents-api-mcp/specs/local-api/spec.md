# Spec Delta

## ADDED Requirements

### Requirement: Contents document

`GET /v1/contents` SHALL return the contents document of the selected workspace
from an existing index, read-only, with no model, egress, or write. It SHALL
accept only an optional `workspace` query and no body. On success the document
SHALL match `idxr contents --json` key for key and value for value: `version` 1,
`command` `contents`, `ok` true, `workspace`, `folder`, `nodes`, and `error`
empty. A failure SHALL use the standard API error envelope, not a 200 document
with `ok` false.

#### Scenario: Contents document

- **WHEN** `GET /v1/contents` runs for a configured workspace with an existing
  index
- **THEN** it returns 200 with the contents document matching `idxr contents
  --json`, including the workspace name and resolved folder

#### Scenario: Empty index

- **WHEN** the workspace has an existing index that holds no file
- **THEN** it returns 200 with `ok` true, `error` empty, and `nodes` as an empty
  list

#### Scenario: Workspace selection

- **WHEN** the request has `?workspace=NAME` for another configured workspace
- **THEN** the document's `workspace` field names that workspace and `folder`
  is its resolved folder, without changing the configuration

#### Scenario: Default workspace

- **WHEN** the request has no `workspace` query
- **THEN** it uses the server default or active workspace and names it in the
  document's `workspace` field

#### Scenario: Request parameters refused

- **WHEN** the request has a body, `folder`, an unknown parameter, a repeated
  `workspace` parameter, or a malformed query string
- **THEN** it returns 400 `bad_request` and reads no index

#### Scenario: Local read without egress

- **WHEN** the workspace has an unconfirmed remote configuration
- **THEN** the contents read proceeds locally without 403 and sends nothing

#### Scenario: Access log workspace

- **WHEN** a contents request completes
- **THEN** the access log entry holds its method, path, status, duration,
  workspace name, and byte counts, and no tree content or passage

#### Scenario: Contents request writes nothing

- **WHEN** a contents request completes
- **THEN** the index, workspace folder, configuration, session store, and state
  directory are unchanged

### Requirement: Contents tree

Folder nodes SHALL carry `type` `folder`, `name`, `path`, `files`, `sections`,
and `children`. File nodes SHALL carry `type` `file`, `name`, `path`, `kind`,
`status`, `pages`, and `children`. Section nodes SHALL carry `type` `section`,
`name`, `file`, `heading`, `first_line`, `last_line`, and `page`. `nodes` and
every `children` SHALL be lists even when empty. Only Markdown files SHALL have
section nodes; PDF and other documents SHALL appear as file nodes.

#### Scenario: Folder and file nodes

- **WHEN** the contents document has folder and file nodes
- **THEN** each node carries its type-specific fields and the folder counts
  cover its children

#### Scenario: Section nodes

- **WHEN** a Markdown file is indexed with headings
- **THEN** its sections appear in file order with heading path and line
  locators

#### Scenario: Children are always lists

- **WHEN** a folder has no child or a file has no section
- **THEN** its `children` field is `[]`, not null

#### Scenario: PDF and other documents

- **WHEN** a PDF, text, HTML, DOCX, or EPUB file is indexed
- **THEN** it appears as a file node with kind, status, and pages, and no
  section nodes

### Requirement: Contents index failures

A missing, unfilled, or older-schema index SHALL return 404 `no_index`. A
pending write-ahead log, a newer-build index, or an index changed while it is
read SHALL return 409 `conflict`. Other index read failures SHALL return 500
`internal`. An ended request context SHALL return the existing timeout,
cancelled, or stopping error. No failure SHALL create or modify an index.

#### Scenario: Missing, unfilled, or older index

- **WHEN** the workspace has no index, an unfilled index file, or an older
  schema index
- **THEN** it returns 404 `no_index` and creates no index

#### Scenario: Pending write-ahead log

- **WHEN** the workspace index has a pending write-ahead log
- **THEN** it returns 409 `conflict` and leaves the index unchanged

#### Scenario: Newer index

- **WHEN** the workspace index was written by a newer build
- **THEN** it returns 409 `conflict` and leaves the index unchanged

#### Scenario: Index changed during read

- **WHEN** another run writes the index while the contents read is in progress
- **THEN** it returns 409 `conflict`

#### Scenario: Other index read failure

- **WHEN** the index cannot be read for another reason
- **THEN** it returns 500 `internal` without a secret or passage

#### Scenario: Ended request context

- **WHEN** the request context ends before the contents read finishes
- **THEN** it uses the existing timeout, cancellation, or stopping error

### Requirement: Contents workspace failures

With no configuration, no configured or active workspace, an unknown workspace
name, or a workspace folder that cannot be resolved, `GET /v1/contents` SHALL
return 404 `not_found`. When the workspace folder contains idxr's own state,
cache, or configuration directory, it SHALL return 409 `conflict`.

#### Scenario: Missing or unknown workspace

- **WHEN** there is no configuration, no workspace, an unknown workspace name,
  or an unresolvable workspace folder
- **THEN** it returns 404 `not_found`

#### Scenario: Folder holds idxr directories

- **WHEN** the workspace folder contains idxr's state, cache, or configuration
  directory
- **THEN** it returns 409 `conflict` and reads no index

## MODIFIED Requirements

### Requirement: Egress scope and confirmation rule

Ask, search, and index start SHALL use the existing session egress rule. A
configuration that sends data off the machine SHALL require the existing
confirmation for that folder. These operations SHALL return 403
`forbidden_egress` with the setup sentence and send nothing when unconfirmed.
Local reads SHALL NOT return 403. Doctor SHALL report an unconfirmed endpoint
as a failed check. No API call SHALL record confirmation.

#### Scenario: Unconfirmed remote configuration

- **WHEN** ask, search, or index start targets a workspace whose configuration
  sends data off the machine without confirmation for that folder
- **THEN** the request returns 403 `forbidden_egress`, sends nothing, and tells
  the caller to run `idxr --setup` in a terminal

#### Scenario: Egress precedes a missing index

- **WHEN** ask, search, or index start targets an unconfirmed remote workspace
  that has no index
- **THEN** the request returns 403 `forbidden_egress`, not `no_index`

#### Scenario: Local reads do not require egress

- **WHEN** citation, contents, sessions, bookmarks, index status, or estimate
  reads a workspace whose remote configuration is unconfirmed
- **THEN** the read proceeds locally without 403 and sends nothing off the
  machine

#### Scenario: Doctor reports the unconfirmed endpoint

- **WHEN** `GET /v1/doctor` examines an unconfirmed remote configuration
- **THEN** it returns a doctor report with a failed check and contacts no
  remote endpoint

#### Scenario: No API call grants confirmation

- **WHEN** any API request is sent with a valid token
- **THEN** no confirmation state is recorded or changed

### Requirement: Read and write boundaries

Read endpoints SHALL use an existing index and SHALL not create one. Reads
SHALL not write the index, sessions, bookmarks, configuration, or an indexed
folder. Only starting or cancelling an index run, an ask that names a session,
and session or bookmark changes SHALL change state. The API SHALL expose no
configuration write, mail sync, evaluation, cache maintenance, or setup
operation, and SHALL write nothing inside an indexed folder.

#### Scenario: Read with no index

- **WHEN** a search, citation, contents, index status, or estimate read targets
  a workspace with no index and no active index run
- **THEN** it returns 404 `no_index` and creates no index

#### Scenario: One-shot ask writes nothing

- **WHEN** `POST /v1/ask` has no session field
- **THEN** it writes nothing to the session store

#### Scenario: A file that is not an index is left alone

- **WHEN** ask or search finds a non-empty database with no idxr tables
- **THEN** it returns 404 `no_index` and leaves the file unchanged

#### Scenario: State directory or token inside a folder

- **WHEN** a request would write state or a token file under an indexed folder
- **THEN** the operation is refused and no file is written inside the folder

### Requirement: Shared core and existing behavior

Every operation SHALL reuse the existing contents, session, ask, search, index,
conversation, doctor, and configuration behavior. Local reads SHALL use the
same configuration, folder, and read-only index checks as the commands, and
model operations SHALL use `internal/session.Open` with the same egress and
redaction rules. The API SHALL NOT open an index or apply safety rules
separately, and question cleaning SHALL be shared with the CLI without changing
CLI behavior.

#### Scenario: Same behavior as the commands

- **WHEN** the same ask, search, citation, contents, doctor, or session read
  runs through the API
- **THEN** it uses the existing behavior, workspace selection, limits, and
  safety rules

#### Scenario: Shared question cleaning

- **WHEN** a question contains control characters or exceeds 2000 characters
- **THEN** the API applies the same cleaning and bounds as the CLI and the CLI
  output and status are unchanged

### Requirement: Error classification

A missing workspace, session, bookmark, or passage SHALL be `not_found`. A
workspace without an index SHALL be `no_index`. An invalid filter, invalid
locator, or session from another workspace SHALL be `bad_request`. An index
that a citation, contents, or estimate read cannot read because a write-ahead
log is pending SHALL be `conflict`. An unavailable chat model that prevents an
answer SHALL be `model_unavailable`. A store or index failure not caused by the
caller SHALL be `internal`.

#### Scenario: Missing resource

- **WHEN** a request names a session, bookmark, workspace, or passage that does
  not exist
- **THEN** it returns 404 `not_found`

#### Scenario: Invalid request input

- **WHEN** a filter, locator, or session workspace is invalid
- **THEN** the request returns 400 `bad_request`

#### Scenario: Pending write-ahead log

- **WHEN** a citation, contents, or estimate read encounters a pending
  write-ahead log
- **THEN** the request returns 409 `conflict`

#### Scenario: Chat model unavailable

- **WHEN** the configured chat model fails before producing text
- **THEN** the request returns 503 `model_unavailable`

#### Scenario: Internal failure

- **WHEN** a store or index operation fails for a reason not caused by the
  request
- **THEN** the request returns 500 `internal` without a secret or passage
