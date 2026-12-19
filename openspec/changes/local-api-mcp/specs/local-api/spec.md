# Spec Delta

## ADDED Requirements

### Requirement: Local API entry point

The tool SHALL provide `idxr serve` with `--listen`, `--workspace`, and
`--token-file` flags. `serve` SHALL listen on a loopback address, print the
bound address and token path to standard error, and print nothing to standard
output. It SHALL not daemonize, SHALL keep running until interrupted, and
SHALL exit with status 130 or 143 on an interrupt or termination signal. It
SHALL refuse to start when the state directory is inside a configured
workspace folder.

#### Scenario: Start and print the address

- **WHEN** `idxr serve --listen 127.0.0.1:0` starts
- **THEN** standard error holds one line with the bound loopback address and
  the token path, standard output is empty, and the process stays in the
  foreground

#### Scenario: Select a default workspace

- **WHEN** `idxr serve --workspace notes` starts
- **THEN** requests without a workspace use `notes`, while a request may name
  another configured workspace

#### Scenario: The state directory is inside a workspace folder

- **WHEN** the resolved state directory is inside a configured workspace folder
- **THEN** startup fails and names the state directory rule

#### Scenario: Interrupt

- **WHEN** the server receives an interrupt or termination signal
- **THEN** it stops accepting requests, cancels active runs, closes open state,
  and exits with the signal status

### Requirement: Loopback listener only

`--listen` SHALL accept a loopback Internet Protocol (IP) literal and port, or
a host name whose every resolved address is loopback, with default
`127.0.0.1:0`. The server SHALL refuse `0.0.0.0`, `::`, a public or
non-loopback address, an invalid port, and a host name that resolves to any
non-loopback address. A port of zero SHALL let the operating system choose a
free port.

#### Scenario: Default loopback bind

- **WHEN** `serve` starts with no `--listen` flag
- **THEN** it binds to a loopback address on an operating-system-chosen port
  and prints the actual address

#### Scenario: Public and wildcard addresses are refused

- **WHEN** `--listen` is `0.0.0.0:8080`, `[::]:8080`, or a public address
- **THEN** startup fails without listening

#### Scenario: A host name reaches only loopback

- **WHEN** `--listen` names a host whose resolved addresses are all loopback
- **THEN** startup binds one of those loopback addresses

#### Scenario: A host name reaches another address

- **WHEN** `--listen` names a host with any non-loopback resolved address
- **THEN** startup fails without listening

### Requirement: Local token file

The server SHALL read its token from `<state dir>/api.token` by default or
`--token-file`. If missing, it SHALL create 32 random bytes as base64url without
a newline, mode 0600 in a directory created mode 0700. If present, it SHALL
require a regular file with no group or other permission bits and SHALL NOT
replace its value. It SHALL print the path and never the value. Rotation SHALL
be stop, delete, start.

#### Scenario: First start creates the token

- **WHEN** the token file is absent and the server starts
- **THEN** the file is created with 32 random bytes in base64url form and mode
  0600, and the printed line contains the path but not the token value

#### Scenario: An unwanted token file

- **WHEN** the existing token file is not a regular file or has group or other
  permission bits
- **THEN** startup fails naming the path and never prints the stored value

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

### Requirement: Egress confirmation rule

Every operation that opens a workspace SHALL go through the same session rule
as the terminal and commands. A configuration that sends data off the machine
SHALL require the existing confirmation for that folder. The API SHALL NOT
record or grant confirmation, and no token SHALL substitute for it. An
unconfirmed configuration SHALL return 403 `forbidden_egress` with a message
that says to run `idxr --setup` in a terminal for that workspace, and SHALL
send nothing.

#### Scenario: Unconfirmed remote configuration

- **WHEN** a workspace uses a configuration that sends data off the machine
  and the setup screen did not confirm it for that folder
- **THEN** the request returns 403 `forbidden_egress`, sends nothing off the
  machine, and tells the caller to run `idxr --setup` in a terminal

#### Scenario: Confirmed remote configuration

- **WHEN** the setup screen confirmed the same remote configuration for that
  folder
- **THEN** the operation proceeds under the existing egress logging and
  redaction rules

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

- **WHEN** an ask, search, or citation read targets a workspace with no index
- **THEN** it returns 404 `no_index` or `not_found` and creates no index

#### Scenario: One-shot ask writes nothing

- **WHEN** `POST /v1/ask` has no session field
- **THEN** it writes nothing to the session store

#### Scenario: State directory inside a folder

- **WHEN** a request would write state under a state directory inside an
  indexed folder
- **THEN** the operation is refused and no file is written inside the folder

### Requirement: One workspace per request

Every call with an optional workspace name SHALL use that workspace or the
active one. A folder given for one run SHALL not be accepted; a `folder` field
SHALL be refused as `bad_request`, because sessions and indexes are keyed by
workspace. Every operation SHALL reuse the existing session, ask, search,
index, conversation, doctor, and configuration behavior rather than opening an
index or enforcing safety rules separately.

#### Scenario: Naming another workspace

- **WHEN** a request names a configured workspace different from the active one
- **THEN** the request uses the named workspace for that call without changing
  the configuration

#### Scenario: Unknown workspace

- **WHEN** a request names a workspace that is not configured
- **THEN** the request returns 404 `not_found`

#### Scenario: Folder field refused

- **WHEN** a request body contains a `folder` field
- **THEN** the request returns 400 `bad_request`

### Requirement: Versioned JSON contract

The API SHALL serve its contract under `/v1` with JSON input and output and
`Content-Type: application/json`. A successful response SHALL be 2xx and a JSON
document. Times SHALL be RFC 3339 strings in local time with an offset. Existing
command documents SHALL keep version 1 and their existing keys, with new keys
added only additively. A breaking change SHALL move to `/v2`.

#### Scenario: Error envelope

- **WHEN** a request is invalid
- **THEN** the response has `{"error":{"code":"...","message":"...","details":{...}}}`
  and the matching non-2xx status

#### Scenario: Existing JSON fields are retained

- **WHEN** an ask or index call succeeds
- **THEN** its document keeps the existing command fields and adds only the
  new API fields such as session and session_saved

### Requirement: Health API document

`GET /v1/health` SHALL return `{"status":"ok","api":"1","version":"<build>"}`
with status 200 and without a bearer token, after the Host check.

#### Scenario: Health document

- **WHEN** `GET /v1/health` runs with an accepted Host
- **THEN** it returns 200 with status `ok`, API version `1`, and the build
  version

### Requirement: Health, workspace, model, and filter reads

`GET /v1/workspaces` SHALL return the active workspace and each workspace name
and resolved folder. `GET /v1/models` SHALL return the configured chat and
embedding backends, model names, context window, and whether a key is present,
without returning a key value and without contacting a model service.
`GET /v1/filters` SHALL return the supported filter names and values for
`folder`, `kind`, `heading`, `after`, and `before`.

#### Scenario: Workspace list

- **WHEN** `GET /v1/workspaces` runs
- **THEN** it returns the active workspace and all configured workspace names
  with their resolved folders

#### Scenario: Models without secrets or calls

- **WHEN** `GET /v1/models` runs with configured backends and keys
- **THEN** it reports names, context window, and key presence without a key
  value and without contacting a model service

#### Scenario: Filter names

- **WHEN** `GET /v1/filters` runs
- **THEN** it lists `folder`, `kind`, `heading`, `after`, and `before` and
  their value forms

### Requirement: Search and citation reads

`POST /v1/search` SHALL search the named workspace with the existing filter,
ranking, and vector path, calling no model and storing nothing. It SHALL
return mode, applied filters, hits with number, path, heading, locator, text,
and score, and dropped passages. `POST /v1/citation` SHALL return a passage and
locator for a path and line range or page, and SHALL return 404 when the index
no longer holds it.

#### Scenario: Search without a model

- **WHEN** `POST /v1/search` runs with a question
- **THEN** it returns hits and dropped passages with no model call and no
  session or bookmark change

#### Scenario: Citation by lines or page

- **WHEN** `POST /v1/citation` names a path and line range, or a page
- **THEN** it returns the stored passage text and its locator

#### Scenario: Citation no longer in the index

- **WHEN** `POST /v1/citation` names a passage the current index does not hold
- **THEN** it returns 404 `not_found`

### Requirement: Ask request and session behavior

`POST /v1/ask` SHALL require an existing index, SHALL not start indexing by
surprise, and SHALL return 404 `no_index` when none exists, even when the
folder changed. With a `session` field it SHALL load stored exchanges as
history and the last stored question as the previous question, then append the
finished exchange. Without a session it SHALL write nothing. The non-streaming
response SHALL return the ask document plus `session` and `session_saved`.

#### Scenario: No index is an error

- **WHEN** `POST /v1/ask` targets a workspace with no index
- **THEN** it returns 404 `no_index` and starts no index run

#### Scenario: Stale index is used as is

- **WHEN** the folder changed after the last index run and `POST /v1/ask` runs
- **THEN** it answers from the existing index without starting a run and
  `GET /v1/index/status` reports the last index time

#### Scenario: Continue a stored session

- **WHEN** `POST /v1/ask` names an existing session
- **THEN** it uses the stored history and previous question, appends the
  finished exchange, and reports the session id and saved status

#### Scenario: One-shot ask

- **WHEN** `POST /v1/ask` has no session
- **THEN** the response reports an empty session and `session_saved` false and
  writes no conversation

### Requirement: Streaming ask events

With `stream: true`, `POST /v1/ask` SHALL return `text/event-stream` with
`retrieved`, `token`, and `done` events. The `done` document SHALL carry the
answer, citations, outcome, session, `session_saved`, and partial state.

#### Scenario: Retrieved, tokens, and done

- **WHEN** a streamed ask finds passages and the model answers
- **THEN** the stream sends `retrieved`, one or more `token` events, and
  `done` with the answer, citations, and outcome

### Requirement: Streaming errors and cancellation

An error before the first token SHALL be an `error` event then close the
stream. An error after tokens SHALL keep the sent text and put
`"outcome":"answered"`, `"partial":true`, and a note in `done`. Closing the
connection SHALL cancel the answer; a partial answer SHALL be saved only when
the request named a session, as a partial save.

#### Scenario: Error before the first token

- **WHEN** a streamed ask fails before it sends any token
- **THEN** it sends one `error` event and closes the stream

#### Scenario: Error after tokens

- **WHEN** the model fails or the answer is cut off after sending tokens
- **THEN** the sent text remains valid and `done` reports an answered outcome
  with partial true and a note

#### Scenario: Client closes the stream

- **WHEN** the connection closes during a streamed ask without a session
- **THEN** the server stops sending tokens and saves no partial answer

#### Scenario: Client closes a session stream

- **WHEN** the connection closes during a streamed ask with a session
- **THEN** the server stops sending tokens and saves the partial exchange as
  the terminal does

### Requirement: Index run start and cancel

`POST /v1/index` SHALL start a run for the workspace and return 202 with the
run id and start time, or 409 `conflict` when a run is active.
`POST /v1/index/cancel` SHALL return 202 when it cancels the active run or 404
when none is active. Closing an events stream SHALL not cancel the run.

#### Scenario: Start a run

- **WHEN** `POST /v1/index` runs for a workspace with no active run
- **THEN** it returns 202 with the run id and start time and the run proceeds

#### Scenario: Second start conflicts

- **WHEN** a second `POST /v1/index` targets a workspace with an active run
- **THEN** it returns 409 `conflict` and the first run continues

#### Scenario: Cancel an active run

- **WHEN** `POST /v1/index/cancel` targets a workspace with an active run
- **THEN** it returns 202 and the run stops through cancellation

#### Scenario: Cancel with no active run

- **WHEN** `POST /v1/index/cancel` targets a workspace with no active run in
  this server
- **THEN** it returns 404 `not_found`

#### Scenario: Closing an event stream

- **WHEN** a client closes `GET /v1/index/events`
- **THEN** only that subscription ends and the run continues

### Requirement: Index status and event stream

`GET /v1/index/status` SHALL report the last summary, active state, phase, and
counts. `GET /v1/index/events` SHALL send a `progress` event per phase change
or at most every 200 milliseconds with the `index.Progress` fields, and a final
`done` event with the summary.

#### Scenario: Progress events are bounded

- **WHEN** a run emits frequent progress updates
- **THEN** the event stream sends at most one progress event every 200
  milliseconds or one per phase change and ends with `done` carrying the
  summary

### Requirement: Index registry and cross-process lock

The server SHALL keep at most one active run per workspace in its process and
SHALL run it under a process-scoped context, not the context of the request
that returned 202. Server shutdown SHALL cancel active runs. The existing index
lock SHALL still protect across processes. Status SHALL report a run from
another process from the lock and index metadata, or say that another process
is writing, and cancel SHALL not stop a run owned by another process.

#### Scenario: Cancel after the start request finishes

- **WHEN** `POST /v1/index` returns 202 and its request ends
- **THEN** the run continues until completion or an explicit cancel or shutdown

#### Scenario: Another process holds the lock

- **WHEN** another `idxr` process indexes the workspace and status is queried
- **THEN** status reports the other writer from the lock and metadata when it
  can, or says that another process is writing

#### Scenario: Cancel another process's run

- **WHEN** another process owns the active run and this server receives cancel
- **THEN** the cancel does not stop the other process's run and reports no
  active run of this server

### Requirement: Session read and delete endpoints

`GET /v1/sessions` SHALL list the workspace's sessions, or every workspace
with `all=true`. `GET /v1/sessions/{id}` SHALL return a session and its
exchanges with citations, and `GET /v1/sessions/{id}/markdown` SHALL return
`text/markdown` without writing a file. `DELETE /v1/sessions/{id}` SHALL
return 204 and remove exchanges and bookmarks only.

#### Scenario: List and show sessions

- **WHEN** sessions are listed for a workspace or with `all=true`, then one is
  shown by id
- **THEN** the list and session fields match `idxr sessions list --json` and
  `idxr sessions show --json`

#### Scenario: Markdown without a file

- **WHEN** `GET /v1/sessions/{id}/markdown` runs
- **THEN** it returns the conversation as `text/markdown` and writes no file

#### Scenario: Delete a session

- **WHEN** `DELETE /v1/sessions/{id}` runs for an existing session
- **THEN** it returns 204 and removes its exchanges and bookmarks but no file
  or note

### Requirement: Bookmark endpoints

`GET /v1/bookmarks` SHALL list the workspace's bookmarks. `POST /v1/bookmarks`
SHALL add a bookmark and return 201, or remove an existing one and return 200
with `"removed":true`. `DELETE /v1/bookmarks/{session}/{exchange}/{citation}`
SHALL return 204, or 404 when absent.

#### Scenario: Toggle a bookmark

- **WHEN** `POST /v1/bookmarks` is called twice for the same session, exchange,
  and citation
- **THEN** the first call returns 201 with the bookmark and the second returns
  200 with removed true

#### Scenario: Delete a missing bookmark

- **WHEN** `DELETE /v1/bookmarks/{session}/{exchange}/{citation}` names an
  absent bookmark
- **THEN** it returns 404 `not_found`

### Requirement: Doctor and embedding estimate reads

`GET /v1/doctor` SHALL return the doctor report with checks carrying name,
status, detail, and hint, using the existing doctor behavior. `POST /v1/estimate`
SHALL return the embedding estimate for the workspace's passages without
vectors, including tokens, time, and cost when a price is set, using the
existing estimate path. Neither read SHALL start an index run or write state.

#### Scenario: Doctor report

- **WHEN** `GET /v1/doctor` runs for a workspace
- **THEN** it returns the existing checks with name, status, detail, and hint

#### Scenario: Estimate with and without a price

- **WHEN** `POST /v1/estimate` runs with and without a configured embedding
  price
- **THEN** it returns tokens and time, and returns cost when a price is set

### Requirement: Session store lifecycle and save failure

The server SHALL open the conversation store lazily and keep it for the
process. Reads SHALL use `conversation.OpenExisting`; a save SHALL open the
store when needed. Writes SHALL be serialized by the store connection. A save
failure after a good answer SHALL return the answer with `"session_saved":false`
and a warning, and SHALL not discard the answer.

#### Scenario: Read without a store

- **WHEN** a session read runs on a machine with no store file
- **THEN** it returns an empty listing or not found as the command does without
  creating a store

#### Scenario: Save opens the store

- **WHEN** an ask with a session runs and no store exists yet
- **THEN** the store is opened and the exchange is saved

#### Scenario: Save failure keeps the answer

- **WHEN** saving the exchange fails after a good model answer
- **THEN** the caller receives the answer with `session_saved` false and a
  warning

### Requirement: Concurrency, bounds, and deadlines

The API SHALL enforce a 64 KiB request body, a 1 to 2000 character cleaned
question, at most four concurrent asks, one index run per workspace, and a
ten-minute ask deadline. An ask beyond four active asks SHALL wait up to one
second for a slot, then return 429 `busy` with `Retry-After: 1`. A timeout
SHALL return 504 `timeout`. A missing or out-of-range field and a malformed
body SHALL return 400 `bad_request`.

#### Scenario: Fifth ask waits and then is busy

- **WHEN** four asks are active and a fifth ask cannot get a slot within one
  second
- **THEN** the fifth ask returns 429 `busy` with a `Retry-After` header

#### Scenario: Ask deadline

- **WHEN** an ask does not finish within ten minutes
- **THEN** it is cancelled and returns 504 `timeout`

#### Scenario: Bounded body and question

- **WHEN** a request body exceeds 64 KiB, has unknown or trailing JSON, or its
  cleaned question is empty or longer than 2000 characters
- **THEN** it returns 400 `bad_request` and performs no work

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
workspace without an index SHALL be `no_index`. An unavailable model or
embedding service SHALL be `model_unavailable`. A store or index failure not
caused by the caller SHALL be `internal`.

#### Scenario: Missing resource

- **WHEN** a request names a session, bookmark, workspace, or passage that does
  not exist
- **THEN** it returns 404 `not_found`

#### Scenario: Model service unavailable

- **WHEN** the configured model or embedding service does not answer
- **THEN** the request returns 503 `model_unavailable`

#### Scenario: Internal failure

- **WHEN** a store or index operation fails for a reason not caused by the
  request
- **THEN** the request returns 500 `internal` without a secret or passage
