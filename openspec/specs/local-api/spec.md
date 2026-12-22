# local-api Specification

## Purpose

Provides a token-protected local HTTP API for searching, asking, citing,
indexing, sessions, bookmarks, and diagnostics on configured workspaces.

## Requirements
### Requirement: Local API entry point

The tool SHALL provide `idxr serve` with `--listen`, `--workspace`, and
`--token-file` flags. It SHALL listen on a loopback address, print the bound
address and token path to standard error, and print nothing to standard output.
It SHALL not daemonize, SHALL keep running until interrupted, and SHALL exit
with status 130 or 143 on an interrupt or termination signal.

#### Scenario: Start and print the address

- **WHEN** `idxr serve --listen 127.0.0.1:0` starts
- **THEN** standard error holds one line with the bound loopback address and
  the token path, standard output is empty, and the process stays in the
  foreground

#### Scenario: Select a default workspace

- **WHEN** `idxr serve --workspace notes` starts
- **THEN** requests without a workspace use `notes`, while a request may name
  another configured workspace

#### Scenario: Interrupt

- **WHEN** the server receives an interrupt or termination signal
- **THEN** it stops accepting requests, cancels active runs, closes open state,
  and exits with the signal status

### Requirement: Local API startup refusal

The server SHALL refuse to start when the state directory is inside a
configured workspace folder, or when a configuration file exists but cannot be
read.

#### Scenario: The state directory is inside a workspace folder

- **WHEN** the resolved state directory is inside a configured workspace folder
- **THEN** startup fails and names the state directory rule

#### Scenario: An invalid configuration refuses startup

- **WHEN** a configuration file exists but cannot be read
- **THEN** startup fails naming the configuration problem, and no token file
  is created

### Requirement: Loopback listener only

`--listen` SHALL accept only `127.0.0.1`, `[::1]`, or a host name whose every
resolved address is `127.0.0.1` or `::1`, with default `127.0.0.1:0`. The
server SHALL refuse `0.0.0.0`, `::`, public or other loopback addresses, an
invalid port, and a host name that resolves to any other address. A port of
zero SHALL let the operating system choose a free port.

#### Scenario: Default loopback bind

- **WHEN** `serve` starts with no `--listen` flag
- **THEN** it binds to `127.0.0.1` on an operating-system-chosen port and
  prints the actual address

#### Scenario: Public and wildcard addresses are refused

- **WHEN** `--listen` is `0.0.0.0:8080`, `[::]:8080`, or a public address
- **THEN** startup fails without listening

#### Scenario: Another loopback address is refused

- **WHEN** `--listen` is `127.0.0.2:0` or a host name that resolves to
  `127.0.0.2`
- **THEN** startup fails without listening

#### Scenario: A host name reaches only the accepted addresses

- **WHEN** `--listen` names a host whose resolved addresses are only
  `127.0.0.1` or `::1`
- **THEN** startup binds one of those addresses

### Requirement: Local token file

The server SHALL read its token from `<state dir>/api.token` or
`--token-file`. If missing, it SHALL create 32 random bytes as base64url
without a newline, mode 0600 in a directory created mode 0700. If present, it
SHALL require a regular file with no group or other permission bits holding a
non-empty UTF-8 token of at most 4096 bytes with no whitespace or control
character, and SHALL NOT replace its value. It SHALL print the path and never
the value.

#### Scenario: First start creates the token

- **WHEN** the token file is absent and the server starts
- **THEN** the file is created with 32 random bytes in base64url form and mode
  0600, and the printed line contains the path but not the token value

#### Scenario: An unwanted token file

- **WHEN** the existing token file is not a regular file, has group or other
  permission bits, is empty, exceeds 4096 bytes, is not UTF-8, or holds
  whitespace or a control character
- **THEN** startup fails naming the path and never prints the stored value

### Requirement: Token path and rotation

A resolved token path inside a configured workspace folder SHALL be refused
without creating a file. Rotation SHALL be stop, delete the file, start the
server again.

#### Scenario: A token path inside a workspace folder

- **WHEN** `--token-file` resolves inside a configured workspace folder
- **THEN** startup fails naming the path and the folder, and creates no file

#### Scenario: Manual rotation

- **WHEN** the server is stopped, the token file is deleted, and the server is
  started again
- **THEN** a new token is created and the old token is refused

### Requirement: Bearer authorization

All routes except `GET /v1/health` SHALL require
`Authorization: Bearer <token>` compared in constant time. A missing or wrong
token SHALL return 401 `unauthorized`. Health SHALL need no token but SHALL
still pass the Host check.

#### Scenario: Missing or wrong token

- **WHEN** a request other than `GET /v1/health` has no bearer token or a wrong
  token
- **THEN** the server returns 401 with code `unauthorized`

#### Scenario: Health needs no token

- **WHEN** `GET /v1/health` has a valid Host header and no bearer token
- **THEN** the server returns 200 with the health document

### Requirement: Host and origin checks

Every request SHALL pass the Host check, including health and preflight
requests. The server SHALL answer only when `Host` is
`127.0.0.1:<bound port>`, `localhost:<bound port>`, or
`[::1]:<bound port>`. It SHALL send no cross-origin resource sharing headers
and SHALL not answer a preflight request, so a browser page cannot read a
response.

#### Scenario: Accepted Host

- **WHEN** a request carries an accepted loopback Host with the bound port
- **THEN** the Host check passes and the request reaches token and handler
  checks

#### Scenario: Another Host name

- **WHEN** a request carries a Host such as `attacker.example` or a loopback
  name with a different port
- **THEN** the server refuses the request before any handler runs

#### Scenario: Browser preflight

- **WHEN** a browser sends an OPTIONS preflight request
- **THEN** the server sends no cross-origin resource sharing headers and does
  not answer the preflight as a successful cross-origin request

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

### Requirement: Privacy of responses and logs

No response SHALL carry an API key, mail password, keyring value, token, or
session secret. Error messages SHALL name settings, folders, models, or
workspaces without secrets and SHALL quote no passage text unless returning a
requested passage. The access log SHALL hold only method, path, status,
duration, workspace name, and byte counts, and SHALL NOT log a question,
answer, passage, Authorization header, token, or request body.

#### Scenario: Error without a secret

- **WHEN** a request fails while a key, password, or token is configured
- **THEN** the error document and log hold no secret value

#### Scenario: Access log fields

- **WHEN** an ask request completes
- **THEN** the access log entry holds its method, path, status, duration,
  workspace name, and byte counts but no question, answer, or passage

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

### Requirement: Workspace selection and query parameters

POST requests SHALL select a workspace by an optional JSON `workspace` field.
GET and DELETE requests SHALL use an optional `workspace` query parameter where
a workspace applies. `GET /v1/sessions` SHALL accept `all=true`. A `folder`
field or query parameter SHALL be refused as `bad_request`. An unknown
workspace SHALL return `not_found`. A request without an active or named
workspace SHALL return `not_found`, except for endpoints that operate without
one.

#### Scenario: Naming another workspace

- **WHEN** a POST request has `workspace` or a GET request has `?workspace=`
- **THEN** the request uses that configured workspace without changing the
  configuration

#### Scenario: Unknown workspace

- **WHEN** a request names a workspace that is not configured
- **THEN** the request returns 404 `not_found`

#### Scenario: Folder field or query refused

- **WHEN** a request body or query contains `folder`
- **THEN** the request returns 400 `bad_request`

#### Scenario: All sessions

- **WHEN** `GET /v1/sessions?all=true` runs
- **THEN** it lists stored sessions from every workspace

#### Scenario: No configuration or workspace

- **WHEN** no configuration exists and a request has no workspace
- **THEN** workspaces returns an empty list, models returns null entries,
  filters returns its static list, and doctor returns a report; a
  workspace-scoped operation returns 404 `not_found`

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

### Requirement: Versioned JSON contract

The API SHALL serve `/v1` with JSON input and output and
`Content-Type: application/json`, except 204 deletes, `text/markdown` session
export, and `text/event-stream` ask and index streams. Existing command
documents SHALL keep version 1 and their existing keys, with new keys added
only additively. A breaking change SHALL move to `/v2`.

#### Scenario: Existing JSON fields are retained

- **WHEN** an ask or index call succeeds
- **THEN** its document keeps the existing command fields and adds only new API
  keys such as `session_saved`

#### Scenario: Non-JSON responses

- **WHEN** a session is deleted, a session is requested as Markdown, or a
  stream is requested
- **THEN** the response is 204, `text/markdown`, or `text/event-stream` as
  appropriate, and an error before a stream uses the JSON error envelope

### Requirement: Error envelope and timestamps

An error SHALL return its status and
`{"error":{"code":"...","message":"...","details":{...}}}`. New API timestamps
SHALL be UTC RFC 3339; embedded command documents keep their command's time
format.

#### Scenario: Error envelope

- **WHEN** a request is invalid
- **THEN** the response has the error object with code, message, and details,
  and the matching non-2xx status

#### Scenario: Times use UTC for new API documents

- **WHEN** a new API document carries a time
- **THEN** it is a UTC RFC 3339 string; session documents use the existing UTC
  form and embedded command documents keep their command format

### Requirement: Health API document

`GET /v1/health` SHALL return `{"status":"ok","api":"1","version":"<build>"}`
with status 200 and without a bearer token, after the Host check.

#### Scenario: Health document

- **WHEN** `GET /v1/health` runs with an accepted Host
- **THEN** it returns 200 with status `ok`, API version `1`, and the build
  version

### Requirement: Workspace and model reads

`GET /v1/workspaces` SHALL return the active workspace and every workspace
name and resolved folder. `GET /v1/models` SHALL return configured chat and
embedding backends, model names, key presence, and chat `context_tokens` and
`context_source`; a null model is null. The context is the configured setting,
the known remote table value, or 0 with source `unknown`, without contacting a
model service. No key value SHALL be returned.

#### Scenario: Workspace list

- **WHEN** `GET /v1/workspaces` runs
- **THEN** it returns the active workspace and all configured workspace names
  with their resolved folders

#### Scenario: Models without secrets or calls

- **WHEN** `GET /v1/models` runs with configured backends and keys
- **THEN** it reports names, backend, context tokens and source, and key
  presence without a key value and without contacting a model service

#### Scenario: A local model with no configured window

- **WHEN** the chat model is local and `chat.context_tokens` is unset
- **THEN** `context_tokens` is 0 and `context_source` is `unknown`

### Requirement: Filter read

`GET /v1/filters` SHALL return the filter names `folder`, `file`, `kind`,
`heading`, `section`, `after`, and `before`, and the accepted kind values
`markdown`, `md`, `pdf`, `text`, `txt`, `html`, `docx`, and `epub`.

#### Scenario: Filter names and kinds

- **WHEN** `GET /v1/filters` runs
- **THEN** it returns all seven filter names and all accepted kind values

### Requirement: Search read

`POST /v1/search` SHALL search the named workspace with the existing filter,
ranking, and vector path, using an existing index without creating or
upgrading one; a missing index SHALL return 404 `no_index`. It SHALL return
`mode`, `notice`, `filters`, numbered `hits`, and `dropped`, and store nothing.
A hit SHALL carry number, path, kind, heading, locator, first_line, last_line,
page, char_start, char_end, text, score, in_keyword, and in_vector.

#### Scenario: Search result fields

- **WHEN** `POST /v1/search` runs with a question
- **THEN** it returns the search document with all locator fields for each hit
  and the dropped passages

#### Scenario: Search with no index

- **WHEN** `POST /v1/search` targets a workspace with no index
- **THEN** it returns 404 `no_index` and creates no index

### Requirement: Search model use

Search SHALL NOT call the chat model. Keyword search SHALL call no model;
hybrid search MAY call the configured embedding model under the egress rule.
An embedding failure SHALL fall back to keyword search with a notice, not a 503
error.

#### Scenario: Keyword search calls no model

- **WHEN** keyword search runs
- **THEN** no model is called and nothing is stored

#### Scenario: Hybrid search may call the embedding model

- **WHEN** hybrid search runs
- **THEN** it may call the configured query embedding model, subject to the
  egress rule and egress log, and returns `mode` hybrid and any `notice`

#### Scenario: Embedding failure degrades to keyword search

- **WHEN** the embedding backend fails during hybrid search
- **THEN** the response returns keyword results with mode keyword and a notice,
  not a 503 error

#### Scenario: Invalid filter

- **WHEN** the question carries an invalid filter
- **THEN** the request returns 400 `bad_request` with field, value, and reason

### Requirement: Citation read

`POST /v1/citation` SHALL accept `path`, optional `workspace`, and locator
fields `kind`, `heading`, `first_line`, `last_line`, `page`, `char_start`, and
`char_end`. It SHALL return the stored passage and locator fields when exactly
one stored passage matches. A missing path or a request with no locator field
SHALL be 400; an ambiguous match SHALL be 400; no match SHALL be 404
`not_found`. It SHALL read the index only and write nothing.

#### Scenario: Citation by exact locator

- **WHEN** `POST /v1/citation` supplies a path and the locator fields of a
  stored passage
- **THEN** it returns that passage text and all its locator fields

#### Scenario: Citation no longer in the index

- **WHEN** `POST /v1/citation` names a passage the current index does not hold
- **THEN** it returns 404 `not_found`

#### Scenario: Missing or ambiguous locator

- **WHEN** `POST /v1/citation` omits `path`, supplies no locator field, or
  supplies fields that match more than one passage
- **THEN** it returns 400 `bad_request` asking for the missing or more locator
  fields

#### Scenario: Local citation read needs no egress

- **WHEN** citation reads a workspace with an unconfirmed remote configuration
- **THEN** it proceeds without 403 and sends nothing

### Requirement: Citation pending log

A citation read SHALL return 409 `conflict` when the read-only index open
reports a pending write-ahead log.

#### Scenario: Citation while the index log is pending

- **WHEN** a citation read finds a pending write-ahead log
- **THEN** it returns 409 `conflict`

### Requirement: Ask request and session behavior

`POST /v1/ask` SHALL require an existing index and SHALL not start indexing.
With a `session` field it SHALL load stored exchanges as history and the last
stored question as the previous question, then append the finished exchange.
A session from another workspace SHALL return 400 `bad_request`. Without a
session it SHALL write nothing. The non-streaming response SHALL be the ask
document plus `session_saved`; `session` is an existing key.

#### Scenario: No index is an error

- **WHEN** `POST /v1/ask` targets a configured workspace with no index
- **THEN** it returns 404 `no_index` and starts no index run

#### Scenario: Stale index is used as is

- **WHEN** the folder changed after the last index run and `POST /v1/ask` runs
- **THEN** it answers from the existing index without starting a run

#### Scenario: Continue a stored session

- **WHEN** `POST /v1/ask` names an existing session of the workspace
- **THEN** it uses the stored history and previous question, appends the
  finished exchange, and reports the session id and saved status

#### Scenario: Session from another workspace

- **WHEN** `POST /v1/ask` names a session of another workspace
- **THEN** it returns 400 `bad_request` and writes nothing

#### Scenario: One-shot ask

- **WHEN** `POST /v1/ask` has no session
- **THEN** the response has an empty session and `session_saved` false and
  writes no conversation

### Requirement: Ask outcome normalization

When no chat model is configured, a `no_passages` result SHALL be reported as
`no_model`. An `answered` result with an error after text SHALL return 200 with
outcome `model_failed` and the partial answer.

#### Scenario: No chat model reports no_model

- **WHEN** no chat model is configured and the search finds no passages
- **THEN** the response is 200 with outcome `no_model`

#### Scenario: Stream error after partial answer

- **WHEN** the answer stream ends with an error after producing text
- **THEN** the response is 200 with outcome `model_failed` and the partial
  answer

### Requirement: Ask outcome status mapping

Non-streaming `POST /v1/ask` SHALL return 200 with the ask document for
`answered`, `no_passages`, `no_model`, `no_room`, `model_empty`, and
`too_long`. `model_failed` before text SHALL return 503 `model_unavailable`. A
filter error SHALL return 400; another search failure 500; the deadline 504.

#### Scenario: Completed outcomes

- **WHEN** an ask ends as answered, no passages, no model, no room, model
  empty, or too long
- **THEN** the response is 200 with the ask document and its outcome

#### Scenario: Model failed before text

- **WHEN** the chat model fails before producing any text
- **THEN** the response is 503 `model_unavailable`

#### Scenario: Invalid filter or search failure

- **WHEN** the question has an invalid filter or search fails internally
- **THEN** the response is 400 `bad_request` or 500 `internal`

#### Scenario: Ask deadline

- **WHEN** an ask does not finish within ten minutes
- **THEN** it is cancelled and returns 504 `timeout`

### Requirement: Streaming ask event payloads

With `stream: true`, `POST /v1/ask` SHALL return `text/event-stream`. `retrieved`
data SHALL have search document fields plus `budget_dropped`: `hits` are the
numbered prompt sources after the token budget, `dropped` holds all
search-dropped passages, and `budget_dropped` holds token-budget-dropped passages.
`token` data SHALL be `{"text":"..."}`. `done` data SHALL be the ask document
plus `session`, `session_saved`, `partial`, and `note`. `error` data SHALL be
the standard error object.

#### Scenario: Retrieved, tokens, and done

- **WHEN** a streamed ask finds passages and the model answers
- **THEN** the stream sends `retrieved`, one or more `token` events, and
  `done` with the answer, citations, and outcome

### Requirement: Streaming ask outcome sequences

A completed outcome without tokens SHALL send `retrieved` then `done`. A
failure before any token SHALL send `error` then close. After tokens, an error
or size limit SHALL send `done` with `outcome: "answered"`, `partial: true`,
and a note.

#### Scenario: Completed outcome without tokens

- **WHEN** a streamed ask ends as no passages, no model, no room, or model
  empty
- **THEN** it sends `retrieved` and `done` with the outcome document and no
  token events

#### Scenario: Error before the first token

- **WHEN** a streamed ask fails before it sends any token
- **THEN** it sends one `error` event with the error envelope and closes the
  stream

#### Scenario: Error after tokens

- **WHEN** the model fails or the answer is cut off after sending tokens
- **THEN** the sent text remains valid and `done` reports an answered outcome
  with partial true and a note

### Requirement: Streaming cancellation and partial save

Closing the connection SHALL cancel the streamed answer and stop further
tokens. A partial answer SHALL be saved only when the request named a session,
as a partial exchange. A save failure after a good answer SHALL return the
answer with `session_saved: false` and a warning.

#### Scenario: Client closes the stream

- **WHEN** the connection closes during a streamed ask without a session
- **THEN** the server stops sending tokens and saves no partial answer

#### Scenario: Client closes a session stream

- **WHEN** the connection closes during a streamed ask with a session
- **THEN** the server stops sending tokens and saves the partial exchange as
  the terminal does

#### Scenario: Session save failure

- **WHEN** saving the exchange fails after a good answer
- **THEN** the caller receives the answer with `session_saved` false and a
  warning

### Requirement: Ask concurrency and bounds

The API SHALL enforce a 64 KiB request body, a 1 to 2000 character cleaned
question, at most four concurrent asks, and a ten-minute ask deadline. An ask
beyond four active asks SHALL wait up to one second for a slot, then return
429 `busy` with `Retry-After: 1`. Read requests SHALL NOT be subject to the
ask concurrency bound.

#### Scenario: Fifth ask waits and then is busy

- **WHEN** four asks are active and a fifth ask cannot get a slot within one
  second
- **THEN** the fifth ask returns 429 `busy` with a `Retry-After` header

#### Scenario: A slot is freed during the wait

- **WHEN** an active ask finishes while a fifth ask is waiting
- **THEN** the fifth ask proceeds within the wait

#### Scenario: Bounded body and question

- **WHEN** a request body exceeds 64 KiB, has unknown or trailing JSON, or its
  cleaned question is empty or longer than 2000 characters
- **THEN** it returns 400 `bad_request` and performs no work

### Requirement: Index run start and cancel

`POST /v1/index` SHALL start a run for the workspace and return 202 with
`workspace` and a UTC `started` time, or 409 `conflict` when a run is active.
`POST /v1/index/cancel` SHALL return 202 with `workspace` and `cancelled: true`
when it cancels the active run, or 404 when none is active. A run SHALL use a
process-scoped context, not the request context. Closing an events stream
SHALL not cancel the run.

#### Scenario: Start a run

- **WHEN** `POST /v1/index` runs for a workspace with no active run
- **THEN** it returns 202 with the workspace and start time and the run proceeds

#### Scenario: Second start conflicts

- **WHEN** a second `POST /v1/index` targets a workspace with an active run
- **THEN** it returns 409 `conflict` and the first run continues

#### Scenario: Cancel an active run

- **WHEN** `POST /v1/index/cancel` targets a workspace with an active run in
  this server
- **THEN** it returns 202 with the workspace and cancelled true, and the run
  stops through cancellation

#### Scenario: Cancel with no active run

- **WHEN** `POST /v1/index/cancel` targets a workspace with no active run in
  this server
- **THEN** it returns 404 `not_found`

#### Scenario: Closing an event stream

- **WHEN** a client closes `GET /v1/index/events`
- **THEN** only that subscription ends and the run continues

### Requirement: Index status read

`GET /v1/index/status` SHALL not open SQLite. It SHALL return `workspace`,
`last_indexed_at`, `active`, `phase`, `done`, `total`, `path`, `plan`, and
`other_process` (`""`, `"write"`, or `"open"`), using file existence, the
sidecar last-indexed file, the active run registry, and lock state. It SHALL
return 404 `no_index` when no index file exists and the server has no active
run.

#### Scenario: Status before and after a run

- **WHEN** status is read for an existing index before a completed run and
  after a completed run
- **THEN** `last_indexed_at` is empty first and is the completed run time after

#### Scenario: Status reports an active run

- **WHEN** a run is active in this server and status is read
- **THEN** status reports active true with the phase and counts and empty
  `other_process`

#### Scenario: Status with no index and no run

- **WHEN** status is read for a workspace with no index and no active run
- **THEN** it returns 404 `no_index`

#### Scenario: Failed or rebuilt run keeps the last-indexed time

- **WHEN** a run is cancelled, fails, or performs a destructive rebuild
- **THEN** `last_indexed_at` retains the previous completed run time

### Requirement: Index event stream

`GET /v1/index/events` SHALL return 404 when this server has no active run.
Otherwise it SHALL stream `progress` events with phase, done, total, path, and
plan, then a `done` event carrying the index document plus `workspace`. It
SHALL send progress immediately on a phase change and otherwise at most once
every 200 milliseconds within a phase. It SHALL not open SQLite.

#### Scenario: Progress events are bounded

- **WHEN** a run emits frequent progress updates
- **THEN** the event stream sends immediately on a phase change, otherwise at
  most one event every 200 milliseconds, and ends with `done` carrying the
  index document and workspace

#### Scenario: No active run for events

- **WHEN** `GET /v1/index/events` is requested with no active run in this server
- **THEN** it returns 404 `not_found`

### Requirement: Index registry and cross-process lock

The server SHALL keep at most one active run per workspace in its process and
SHALL cancel active runs on shutdown. The existing index lock SHALL protect
across processes. The lock probe SHALL ignore locks held by this server; an
active in-process run takes precedence. Status SHALL report another process's
write lock as `write` or open lock as `open`; cancel SHALL not stop a run owned
by another process.

#### Scenario: Cancel after the start request finishes

- **WHEN** `POST /v1/index` returns 202 and its request ends
- **THEN** the run continues until completion or an explicit cancel or shutdown

#### Scenario: Another process holds the write lock

- **WHEN** another `idxr` process is writing the index and status is read
- **THEN** `other_process` is `write`

#### Scenario: Another process holds the open lock

- **WHEN** another process holds only the open lock and status is read
- **THEN** `other_process` is `open`

#### Scenario: This server's own locks are not another process

- **WHEN** this server holds an open lock for a request while another request
  reads status
- **THEN** `other_process` is `""`

#### Scenario: Cancel another process's run

- **WHEN** another process owns the active run and this server receives cancel
- **THEN** the cancel does not stop the other process's run and returns 404

### Requirement: Session read and delete endpoints

`GET /v1/sessions` SHALL list the workspace's sessions, or every workspace
with `all=true`. `GET /v1/sessions/{id}` SHALL return a session and its
exchanges with citations and an `exchange` sequence field. Missing ids SHALL
return 404. `GET /v1/sessions/{id}/markdown` SHALL return `text/markdown`
without writing a file. `DELETE /v1/sessions/{id}` SHALL return 204 and remove
exchanges and bookmarks only.

#### Scenario: List and show sessions

- **WHEN** sessions are listed for a workspace or with `all=true`, then one is
  shown by id
- **THEN** the list and session fields match `idxr sessions list --json` and
  `idxr sessions show --json`, with the additive `exchange` field

#### Scenario: Missing session

- **WHEN** `GET` or `DELETE` names a session id that does not exist
- **THEN** it returns 404 `not_found`

#### Scenario: Markdown without a file

- **WHEN** `GET /v1/sessions/{id}/markdown` runs
- **THEN** it returns the conversation as `text/markdown` and writes no file

#### Scenario: Delete a session

- **WHEN** `DELETE /v1/sessions/{id}` runs for an existing session
- **THEN** it returns 204 and removes its exchanges and bookmarks but no file
  or note

### Requirement: Bookmark list

`GET /v1/bookmarks` SHALL list the workspace's bookmarks with session,
exchange, citation, at, question, answer, body, and source when cited. Source
SHALL carry number, path, kind, locator, first_line, last_line, page, and
heading.

#### Scenario: List bookmarks

- **WHEN** `GET /v1/bookmarks` runs for a workspace
- **THEN** it returns the bookmark documents with the persistent exchange
  sequence and optional source

### Requirement: Bookmark toggle and delete

`POST /v1/bookmarks` SHALL accept session, exchange, and optional citation
(default 0) and return 201 with the bookmark or 200 with `removed: true`.
`DELETE /v1/bookmarks/{session}/{exchange}/{citation}` SHALL return 204 or 404.
`exchange` SHALL be the persistent exchange sequence.

#### Scenario: Toggle a bookmark

- **WHEN** `POST /v1/bookmarks` is called twice for the same session, exchange,
  and citation
- **THEN** the first call returns 201 with the bookmark and the second returns
  200 with removed true

#### Scenario: Delete a missing bookmark

- **WHEN** `DELETE /v1/bookmarks/{session}/{exchange}/{citation}` names an
  absent bookmark
- **THEN** it returns 404 `not_found`

### Requirement: Doctor read

`GET /v1/doctor` SHALL return 200 with the existing doctor document, including
failed and skipped checks, without requiring configuration or egress
confirmation. An unknown workspace query SHALL return 404.

#### Scenario: Doctor report

- **WHEN** `GET /v1/doctor` runs with failed or skipped checks
- **THEN** it returns 200 with the checks, statuses, details, hints, and ok
  false as appropriate

#### Scenario: Doctor without configuration

- **WHEN** no configuration exists and `GET /v1/doctor` runs
- **THEN** it returns a report with the failed configuration check and 200

#### Scenario: Unknown doctor workspace

- **WHEN** `GET /v1/doctor?workspace=unknown` runs
- **THEN** it returns 404 `not_found`

### Requirement: Estimate model change and rate

`POST /v1/estimate` SHALL use a public read-only helper receiving the configured
embedding model and backend identity without calling Embed. If the recorded
model or backend differs, the helper SHALL count every chunk for re-embedding;
otherwise it SHALL count chunks without vectors. It SHALL use the recorded rate
for that identity.

#### Scenario: Estimate after a model change

- **WHEN** the configured embedding model or backend differs from the recorded
  one
- **THEN** the estimate counts every chunk for re-embedding

#### Scenario: Estimate uses the recorded rate

- **WHEN** the configured model and backend match the recorded identity and a
  rate was recorded
- **THEN** the estimate computes seconds from that recorded rate

### Requirement: Estimate response and boundaries

The estimate document SHALL have `passages`, `tokens`, `seconds`, `cost_usd`,
`price_per_million`, and `remote`. `cost_usd` and `price_per_million` SHALL be
zero unless the backend is remote and a price is set. A keyword-only workspace
SHALL return zero passages and tokens; a missing index SHALL return 404
`no_index`. It SHALL not start a run or write state.

#### Scenario: Estimate with and without a price

- **WHEN** `POST /v1/estimate` runs for a remote priced backend, a local
  backend, and a keyword-only workspace
- **THEN** cost and price are nonzero only for the remote priced backend; local
  and keyword-only return zero cost and price, and keyword-only returns zero
  passages and tokens

#### Scenario: Estimate with no index

- **WHEN** `POST /v1/estimate` targets a workspace with no index
- **THEN** it returns 404 `no_index` and creates no index

### Requirement: Session store lifecycle

The server SHALL open one conversation store lazily and keep it for the
process. Reads SHALL use `conversation.OpenExisting`; a save SHALL open the
store when needed. Writes SHALL be serialized by the store connection. The
server SHALL NOT cache `internal/session.Session` or `search.Engine` across
requests in the first version; each request SHALL open what it needs and close
it. A save failure after a good answer SHALL return the answer with
`session_saved` false and a warning.

#### Scenario: Read without a store

- **WHEN** a session read runs on a machine with no store file
- **THEN** it returns an empty listing or not found without creating a store

#### Scenario: Save opens the store

- **WHEN** an ask with a session runs and no store exists yet
- **THEN** the store is opened and the exchange is saved

#### Scenario: Concurrent requests do not share an engine

- **WHEN** concurrent asks target the same workspace
- **THEN** each request opens and closes its own session and engine, and the
  conversation store writes are serialized

#### Scenario: Save failure keeps the answer

- **WHEN** saving the exchange fails after a good model answer
- **THEN** the caller receives the answer with `session_saved` false and a
  warning

### Requirement: Error status mapping

The API SHALL map errors to these statuses: `bad_request` 400, `unauthorized`
401, `forbidden_egress` 403, `not_found` and `no_index` 404, `conflict` 409,
`busy` 429, `model_unavailable` 503, `timeout` 504, and `internal` 500. The
response SHALL use the error envelope with the matching code.

#### Scenario: Error code matches status

- **WHEN** a request fails with any documented error code
- **THEN** the response status is the mapped status and the error code matches
  the cause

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

### Requirement: Workspace overrides in the API

Workspace-scoped API requests SHALL use the effective settings of the selected
workspace: the named workspace, the active workspace when the request omits
`workspace`, or the server default workspace. `GET /v1/models` and
`GET /v1/workspaces` SHALL report global models and workspace names and
folders only, where global means the top-level configuration with environment
variables and no workspace overrides. Egress confirmation SHALL use the
effective workspace settings.

#### Scenario: Search uses workspace overrides

- **WHEN** `POST /v1/search` targets a workspace with overrides
- **THEN** it uses that workspace's effective search mode, query embedding
  backend and model, and relevance floor, and the tokenizer recorded in the
  index

#### Scenario: Ask uses workspace overrides

- **WHEN** `POST /v1/ask` targets a workspace with overrides
- **THEN** it uses that workspace's effective search mode, embedding backend
  and model, relevance floor, and re-ranking settings, and the tokenizer
  recorded in the index

#### Scenario: Index start uses workspace overrides

- **WHEN** `POST /v1/index` targets a workspace with overrides
- **THEN** it uses that workspace's effective tokenizer, search mode, embedding
  backend and model, embedding price, and OCR language

#### Scenario: Estimate uses workspace embedding overrides

- **WHEN** `POST /v1/estimate` targets a workspace with embedding overrides
- **THEN** it uses that workspace's effective embedding model and price

#### Scenario: Doctor uses workspace overrides

- **WHEN** `GET /v1/doctor?workspace=NAME` runs for a workspace with overrides
- **THEN** the report reflects that workspace's effective folder, search mode,
  embedding backend and model, relevance floor, and egress settings

#### Scenario: Omitted workspace uses the active workspace

- **WHEN** a request omits `workspace` and the active workspace has overrides
- **THEN** the request uses the active workspace's effective settings

#### Scenario: Server default workspace uses its overrides

- **WHEN** the server starts with a default workspace and a request omits
  `workspace`
- **THEN** the request uses that default workspace's effective settings

#### Scenario: Models and workspaces stay global

- **WHEN** `GET /v1/models` or `GET /v1/workspaces` runs while workspaces hold
  overrides
- **THEN** models reports global models and workspaces reports names and
  folders without override objects

#### Scenario: Egress confirmation follows the workspace

- **WHEN** a workspace override enables remote embeddings and the request
  targets that workspace
- **THEN** the existing egress confirmation rule applies to that workspace's
  effective remote settings

#### Scenario: Disabled remote embeddings need no confirmation

- **WHEN** global settings enable remote embeddings and a workspace override
  disables them
- **THEN** a request targeting that workspace needs no remote confirmation and
  uses that workspace's egress identity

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
