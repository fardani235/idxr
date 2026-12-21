# Spec Delta

## ADDED Requirements

### Requirement: Related endpoint

`POST /v1/related` SHALL accept optional `workspace`, required `path`, and optional `kind`, `heading`, `first_line`, `last_line`, `page`, `char_start`, and `char_end` in a JSON body, with no query. It SHALL run the related operation for the selected workspace and return 200 with the related document. It SHALL read only the index, open no model, apply no egress rule, and write nothing.

#### Scenario: Related document response

- **WHEN** `POST /v1/related` supplies a locator matching one stored passage
- **THEN** the response is 200 with the related document, its `source`, its ordered `related` entries, its mode, and its notice

#### Scenario: Workspace selection

- **WHEN** the body names a workspace, or omits `workspace` for the active or server default workspace
- **THEN** the selected workspace's index and settings are used and the document names that workspace

#### Scenario: Request parameters refused

- **WHEN** the request has a query, a `folder` field, an unknown field, a wrong type, or a malformed body
- **THEN** it returns 400 `bad_request` and reads no index

#### Scenario: Local read without egress

- **WHEN** the selected workspace has an unconfirmed remote configuration
- **THEN** the related request returns 200 without 403 and sends nothing

#### Scenario: Access log workspace

- **WHEN** a related request completes
- **THEN** the access log entry holds its method, path, status, duration, workspace name, and byte counts, and no passage or text

#### Scenario: Related request writes nothing

- **WHEN** a related request completes
- **THEN** the index, workspace folder, configuration, session store, and state directory are unchanged

### Requirement: Related endpoint failures

Missing path, no locator field, invalid locator, or an ambiguous match SHALL
return 400 `bad_request`. No matching passage, unknown workspace, or missing,
unfilled, or older index SHALL return 404 `not_found` or `no_index`. A
workspace folder holding idxr's own directories, a pending write-ahead log, a
newer index, or an index changed during the read SHALL return 409 `conflict`.
Other read failures 500 `internal`; ended requests use existing errors.
Failures create or change nothing.

#### Scenario: Invalid or ambiguous locator

- **WHEN** the body omits `path` or every locator field, supplies an invalid field, or matches more than one passage
- **THEN** it returns 400 `bad_request` and names the field or locator problem

#### Scenario: Missing passage or workspace

- **WHEN** the locator matches no passage, the workspace is unknown, or the configuration has no usable workspace
- **THEN** it returns 404 `not_found` without reading a passage

#### Scenario: Missing or older index

- **WHEN** the workspace has no index, an unfilled index, or an index of an older schema
- **THEN** it returns 404 `no_index` and creates no index

#### Scenario: Folder contains idxr directories

- **WHEN** the selected workspace folder contains idxr's state, cache, or configuration directory
- **THEN** it returns 409 `conflict` and reads nothing

#### Scenario: Pending or newer index

- **WHEN** the index has a pending write-ahead log, was written by a newer build, or changes while it is read
- **THEN** it returns 409 `conflict` and leaves the index unchanged

#### Scenario: Unreadable index or ended request

- **WHEN** the index cannot be read for another reason or the request ends first
- **THEN** the request returns 500 `internal` without a secret or passage, or the existing timeout, cancellation, or stopping error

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

- **WHEN** citation, related, contents, sessions, bookmarks, index status, or
  estimate reads a workspace whose remote configuration is unconfirmed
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

- **WHEN** a search, citation, related, contents, index status, or estimate
  read targets a workspace with no index and no active index run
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

Every operation SHALL reuse the existing contents, session, ask, search,
citation, related, index, conversation, doctor, and configuration behavior.
Local reads SHALL use the same configuration, folder, and read-only index
checks as the commands, and model operations SHALL use `internal/session.Open`
with the same egress and redaction rules. The API SHALL NOT open an index or
apply safety rules separately, and question cleaning SHALL be shared with the
CLI without changing CLI behavior.

#### Scenario: Same behavior as the commands

- **WHEN** the same ask, search, citation, related, contents, doctor, or
  session read runs through the API
- **THEN** it uses the existing behavior, workspace selection, limits, and
  safety rules

#### Scenario: Shared question cleaning

- **WHEN** a question contains control characters or exceeds 2000 characters
- **THEN** the API applies the same cleaning and bounds as the CLI and the CLI
  output and status are unchanged

### Requirement: Error classification

A missing workspace, session, bookmark, or passage SHALL be `not_found`. A
workspace without an index SHALL be `no_index`. An invalid filter, invalid
locator, or session from another workspace SHALL be `bad_request`. A pending
write-ahead log on a citation, related, contents, or estimate read SHALL be
`conflict`. An unavailable chat model that prevents an answer SHALL be
`model_unavailable`. A store or index failure not caused by the caller SHALL be
`internal`.

#### Scenario: Missing resource

- **WHEN** a request names a session, bookmark, workspace, or passage that does
  not exist
- **THEN** it returns 404 `not_found`

#### Scenario: Invalid request input

- **WHEN** a filter, locator, or session workspace is invalid
- **THEN** the request returns 400 `bad_request`

#### Scenario: Pending write-ahead log

- **WHEN** a citation, related, contents, or estimate read encounters a pending
  write-ahead log
- **THEN** the request returns 409 `conflict`

#### Scenario: Chat model unavailable

- **WHEN** the configured chat model fails before producing text
- **THEN** the request returns 503 `model_unavailable`

#### Scenario: Internal failure

- **WHEN** a store or index operation fails for a reason not caused by the
  request
- **THEN** the request returns 500 `internal` without a secret or passage
