# mcp-server Specification

## Purpose

Provides a Model Context Protocol server over standard input and output that
exposes workspace-scoped search, answer, index, session, bookmark, and
diagnostic operations as tools for agents and editors.

## Requirements
### Requirement: MCP entry point and transport

The tool SHALL provide `idxr mcp` with an optional `--workspace` flag. It SHALL
speak the Model Context Protocol (MCP) over standard input and standard output
using one JSON-RPC message per line. Standard output SHALL carry protocol
messages only and every log or diagnostic line SHALL go to standard error. The
parent process SHALL start and stop it.

#### Scenario: Protocol messages and logs stay separate

- **WHEN** a client exchanges initialize, tools/list, and tools/call messages
  with `idxr mcp` over pipes
- **THEN** standard output holds only protocol JSON messages and diagnostics
  appear on standard error

#### Scenario: Default workspace

- **WHEN** `idxr mcp --workspace notes` starts and a workspace-scoped tool call
  omits workspace
- **THEN** the call uses `notes`, while a tool call may name another configured
  workspace

### Requirement: MCP startup and shutdown

`idxr mcp` SHALL refuse to start when the state directory is inside a
configured workspace folder, or when a configuration file exists but cannot be
read. On shutdown it SHALL stop handling messages, cancel active work including
index runs, close open state, and exit with status 130 on an interrupt or 143
on a termination signal.

#### Scenario: State directory inside a workspace folder

- **WHEN** the resolved state directory is inside a configured workspace folder
- **THEN** startup fails naming the state directory rule

#### Scenario: Invalid configuration

- **WHEN** a configuration file exists but cannot be read
- **THEN** startup fails naming the configuration problem

#### Scenario: Interrupt during an active index run

- **WHEN** the process receives an interrupt or termination signal while an
  index run is active
- **THEN** it cancels the run, stops handling messages, closes open state, and
  exits with the signal status

### Requirement: Initialization and capabilities

The server SHALL implement the MCP initialize lifecycle and announce
`serverInfo` with the name `idxr`, the build version, and the protocol version
it implements. It SHALL advertise the `tools` capability only and SHALL NOT
advertise `resources` or `prompts` in this version. It SHALL implement
`tools/list` and `tools/call`.

#### Scenario: Initialize

- **WHEN** a client sends an `initialize` request
- **THEN** the result names the server `idxr`, includes the build and protocol
  version, and advertises the `tools` capability

#### Scenario: Capabilities are tools only

- **WHEN** the client reads the initialized server capabilities
- **THEN** `tools` is present and `resources` and `prompts` are absent

#### Scenario: Unknown method

- **WHEN** a client sends a JSON-RPC method the server does not implement
- **THEN** the server returns a JSON-RPC protocol error

### Requirement: Shared core and workspace selection

MCP tools SHALL be thin wrappers over the same shared core as the HTTP
endpoints and SHALL reuse the existing contents, session, ask, search,
citation, related, index, conversation, doctor, and configuration behavior.
Workspace-scoped tools SHALL accept optional `workspace` and use the active
workspace by default. A folder input SHALL be refused. Local reads SHALL not
apply the egress rule; ask, search, and index start SHALL use it.

#### Scenario: Same result through both transports

- **WHEN** the same ask, search, citation, related, contents, or session read
  runs through an HTTP endpoint and its MCP tool
- **THEN** both use the same core behavior, workspace selection, limits, and
  result documents

#### Scenario: Workspace-scoped and non-workspace tools

- **WHEN** a client lists tool inputs
- **THEN** `contents`, `search`, `ask`, `citation`, `related`, `index_status`,
  `index_start`, `index_cancel`, `sessions`, `bookmarks`, `doctor`, and
  `estimate` accept optional `workspace`; `workspaces`, `models`, `filters`,
  `session_get`, `session_delete`, and `bookmark_toggle` do not

#### Scenario: Unconfirmed egress through MCP

- **WHEN** an `ask`, `search`, or `index_start` tool call opens a workspace
  whose remote configuration was not confirmed
- **THEN** the call returns a tool error with the setup sentence, sends
  nothing, and records no confirmation

#### Scenario: A folder argument

- **WHEN** a tool call supplies a folder field
- **THEN** it fails as invalid input and performs no operation

### Requirement: Workspace, search, and citation tools

The server SHALL expose `workspaces` (no input) returning the workspace list
and active workspace; `search` with `question` and optional `workspace`
returning the search document, without calling the chat model; and `citation`
with optional `workspace`, required `path`, and optional `kind`, `heading`,
`first_line`, `last_line`, `page`, `char_start`, and `char_end` returning the
passage and locator. These tools SHALL be read-only.

#### Scenario: Search result through MCP

- **WHEN** the `search` tool runs with a question
- **THEN** it returns the search document with `mode`, `notice`, `filters`,
  hits with all locator fields, and dropped passages, without a chat model call

#### Scenario: Citation lookup through MCP

- **WHEN** the `citation` tool supplies a path and locator fields
- **THEN** it returns the passage text and locator, or a tool error when no
  passage matches or the locator is missing or ambiguous

#### Scenario: Workspaces tool

- **WHEN** the `workspaces` tool runs
- **THEN** it returns the active workspace and configured workspace list

### Requirement: Ask tool input and result

The `ask` tool SHALL accept `question`, optional `workspace`, and optional
`session`. It SHALL return the final answer, citations, cost, outcome, session
id, and saved status in `structuredContent`; its readable text SHALL contain
the answer or reason, numbered sources, warnings, and session saved status.

#### Scenario: Completed ask outcomes

- **WHEN** the `ask` tool ends as answered, no passages, no model, no room,
  model empty, or too long
- **THEN** it returns a tool result with the outcome and structured content

#### Scenario: Partial answer after a stream error

- **WHEN** the ask stream ends with an error after producing text
- **THEN** it returns a tool result with outcome `model_failed` and the partial
  answer

### Requirement: Ask tool session and errors

With a session the `ask` tool SHALL continue that conversation; without one it
SHALL write nothing. It SHALL return a tool error for egress refusal, missing
index, invalid filter, session from another workspace, timeout, or model
failure before text.

#### Scenario: Ask with and without a session

- **WHEN** the `ask` tool runs without a session and again with a session id
- **THEN** the first returns an empty session and saved status false, and the
  second continues the stored conversation, appends the exchange, and reports
  the session id and saved status

#### Scenario: Ask failure

- **WHEN** the `ask` tool hits a missing index, invalid filter, timeout, or
  model failure before text
- **THEN** it returns a tool result with `isError: true` and a message naming
  the cause

### Requirement: Index tools

The server SHALL expose `index_status` (read) with optional `workspace`
returning the index status document; `index_start` with optional `workspace`
returning the run workspace and start time, or a conflict when one is active;
and `index_cancel` with optional `workspace` returning workspace and
`cancelled: true`. `index_cancel` with no active run SHALL return a tool error.

#### Scenario: Start returns at once

- **WHEN** the `index_start` tool runs for a workspace with no active run
- **THEN** it returns the workspace and start time without waiting for the run
  to finish

#### Scenario: Start conflict

- **WHEN** `index_start` runs while this server already has an active run for
  the workspace
- **THEN** it returns a tool error with conflict wording and the active run
  continues

#### Scenario: Status and cancel

- **WHEN** `index_status` polls an active run and `index_cancel` is called
- **THEN** status reports the active phase, counts, last-indexed time, and
  other-process state, cancel reports workspace and cancelled true, and status
  then reports no active run

#### Scenario: Cancel with no active run

- **WHEN** `index_cancel` runs with no active run for the workspace
- **THEN** it returns a tool error

### Requirement: Session tools

The server SHALL expose `sessions` with optional `workspace` and optional
`all` returning stored sessions; `session_get` with required `id` returning the
session and exchanges with the persistent `exchange` sequence field; and
`session_delete` with required `id` removing exchanges and bookmarks only.
Session deletion SHALL ask no confirmation prompt and SHALL rely on the client
to ask its user.

#### Scenario: List and get sessions

- **WHEN** `sessions` runs for a workspace or with all true, then `session_get`
  names an id
- **THEN** both return the stored session fields with the additive `exchange`
  sequence field

#### Scenario: Missing session

- **WHEN** `session_get` or `session_delete` names an unknown id
- **THEN** it returns a tool error

#### Scenario: Delete a session

- **WHEN** `session_delete` names an existing session
- **THEN** it returns confirmation that the session was removed and removes no
  file or note

### Requirement: Bookmark tools

The server SHALL expose `bookmarks` with optional `workspace` returning the
bookmark documents and `bookmark_toggle` with required `session` and `exchange`
and optional `citation` (default 0) returning whether the bookmark was added
or removed and the bookmark when added. `exchange` SHALL be the persistent
exchange sequence.

#### Scenario: Toggle a bookmark

- **WHEN** `bookmark_toggle` runs twice for the same session, exchange, and
  citation
- **THEN** the first reports added with the bookmark and the second reports
  removed

#### Scenario: List bookmarks

- **WHEN** the `bookmarks` tool runs for a workspace
- **THEN** it returns the bookmark documents with persistent exchange
  sequences and optional sources

### Requirement: Doctor and model tools

The server SHALL expose `doctor` (read) with optional `workspace` returning the
doctor report, and `models` (read, no input) returning configured models,
limits, and key presence without a key value or model service call. Doctor
SHALL work without configuration and SHALL return a report for an unconfirmed
remote configuration. These tools SHALL not write state.

#### Scenario: Doctor through MCP

- **WHEN** the `doctor` tool runs for a workspace with failed or skipped checks
- **THEN** it returns the existing checks with name, status, detail, and hint

#### Scenario: Models without secrets

- **WHEN** the `models` tool runs with configured backends and keys
- **THEN** it returns names, backends, context information, and key presence
  without a key value and without contacting a model service

### Requirement: Filter and estimate tools

The server SHALL expose `filters` (read, no input) returning all seven filter
names and accepted kind values, and `estimate` (read) with optional `workspace`
returning the embedding estimate. These tools SHALL not start an index run or
write state.

#### Scenario: Filters through MCP

- **WHEN** the `filters` tool runs
- **THEN** it returns all seven filter names and all accepted kind values

#### Scenario: Estimate through MCP

- **WHEN** the `estimate` tool runs for a workspace
- **THEN** it returns passages, tokens, time, remote state, and nonzero cost and
  price only for a remote priced backend, with no index run and no state write

#### Scenario: Estimate after a model change

- **WHEN** the configured embedding model or backend differs from the recorded
  one
- **THEN** the estimate counts every chunk for re-embedding

### Requirement: Tool schemas and content

Every tool SHALL declare an `inputSchema` and an `outputSchema` in JSON Schema.
The `ask` and `search` results SHALL also appear in `structuredContent` so a
client can read citations as data. The text content SHALL hold the answer with
its numbered sources as a person would read it. Invalid arguments inside a
known tool SHALL return a tool result with `isError: true`.

#### Scenario: Schemas are listed

- **WHEN** a client sends `tools/list`
- **THEN** each listed tool has a name, description, input schema, and output
  schema

#### Scenario: Structured answer content

- **WHEN** the `ask` or `search` tool succeeds
- **THEN** its result has `structuredContent` with the data and text content
  with the readable answer or passages

#### Scenario: Invalid tool input

- **WHEN** a tool call omits a required field or gives an unknown or
  out-of-range field inside a known tool's arguments
- **THEN** the result has `isError: true` with a message naming the field and
  performs no operation

### Requirement: Read-only and destructive annotations

The server SHALL set `readOnlyHint: true` only for tools that only read. `ask`
SHALL set `readOnlyHint: false`. `session_delete` SHALL set `destructiveHint:
true` and `idempotentHint: false`. `index_start` SHALL set `idempotentHint:
false`.

#### Scenario: Read-only annotation

- **WHEN** a client reads the annotations for a read-only tool such as
  `workspaces`, `search`, or `citation`
- **THEN** `readOnlyHint` is true and the tool performs no write

#### Scenario: Ask is not read-only

- **WHEN** a client reads the annotations for `ask`
- **THEN** `readOnlyHint` is false

#### Scenario: Destructive session delete

- **WHEN** a client reads the annotations for `session_delete`
- **THEN** `destructiveHint` is true and `idempotentHint` is false

#### Scenario: Index start is not idempotent

- **WHEN** a client reads the annotations for `index_start`
- **THEN** `idempotentHint` is false

### Requirement: Open-world annotations

`openWorldHint` SHALL be false for local-only read tools, true for `ask`, true
for `index_start` when the effective settings of the global configuration or
any workspace use remote embeddings, true for `search` only when those
effective settings use remote query embeddings, and true for `doctor` because
doctor may contact a configured remote endpoint for its model list.

#### Scenario: Index start open-world

- **WHEN** a client reads the `index_start` annotation with a local and then a
  remote embedding backend
- **THEN** `openWorldHint` is false locally and true for the remote backend

#### Scenario: Search open-world only with remote embeddings

- **WHEN** a client reads the `search` annotation with local and then with
  remote query embeddings, globally or in a workspace override
- **THEN** `openWorldHint` is false for local embeddings and true for remote
  embeddings

#### Scenario: Doctor is open-world

- **WHEN** a client reads the `doctor` annotation
- **THEN** `openWorldHint` is true

### Requirement: MCP answer and index progress

MCP SHALL have no token stream for a tool result; the `ask` tool SHALL return
the final answer. `index_start` SHALL return at once. When the client supplies
a progress token, the server SHALL send `notifications/progress` until the run
ends. `index_cancel` SHALL stop the run and `index_status` SHALL report the
last status.

#### Scenario: Ask returns the final answer

- **WHEN** the `ask` tool is called
- **THEN** it returns once with the final answer and does not emit token
  notifications

#### Scenario: Cancel stops progress

- **WHEN** `index_cancel` cancels the active run
- **THEN** progress notifications for that run stop and `index_status` reports
  the last status

### Requirement: MCP progress fields

Progress notifications SHALL set `progress` to `done`, `total` to `total`, and
`message` to compact JSON holding `phase`, `path`, and `plan` when present. On
normal completion the final notification SHALL report phase `done` and
`cancelled: false`; on cancellation it SHALL report phase `done` and
`cancelled: true` with the last counts, then stop.

#### Scenario: Index progress notifications

- **WHEN** `index_start` is called with a progress token
- **THEN** the server sends progress notifications with the mapped fields and a
  final phase `done` with cancelled false, then stops them

#### Scenario: Cancelled index sends a final notification

- **WHEN** the active index run is cancelled
- **THEN** the server sends a final notification with phase `done` and
  cancelled true and the last counts, then stops

### Requirement: Tool and protocol errors

A tool error SHALL return `isError: true` and a text line that names the cause.
A refusal a person must act on, including an unconfirmed remote configuration,
SHALL be a tool error carrying the setup sentence, not a JSON-RPC protocol
error. Invalid arguments inside a known tool SHALL be a tool error. Malformed
JSON-RPC requests, unknown methods, invalid JSON-RPC parameters, and unknown
tool names SHALL be JSON-RPC protocol errors. Tool errors SHALL carry no secret
or unrequested passage text.

#### Scenario: Egress refusal is a tool error

- **WHEN** an `ask`, `search`, or `index_start` tool call hits an unconfirmed
  remote configuration
- **THEN** the result has `isError: true` with the setup sentence and is not a
  JSON-RPC protocol error

#### Scenario: Unknown tool

- **WHEN** a client calls a tool name that is not listed
- **THEN** the server returns a JSON-RPC protocol error

#### Scenario: Invalid tool arguments

- **WHEN** a known tool receives an unknown field or a missing required field
- **THEN** the result has `isError: true` with a message naming the field

#### Scenario: Invalid JSON-RPC parameters

- **WHEN** a JSON-RPC `tools/call` request is malformed or lacks a valid tool
  name or arguments object
- **THEN** the server returns a JSON-RPC protocol error

### Requirement: MCP instructions

The server SHALL send an `instructions` string with three rules: one corpus is
one workspace and the active workspace is used when none is named; pass
`session` to continue a conversation and without it nothing is stored; and a
citation is a path and a locator opened through `citation` or the editor
rather than a guessed line.

#### Scenario: Instructions are present

- **WHEN** a client initializes the MCP server
- **THEN** the initialize result includes instructions stating the workspace,
  session, and citation rules

### Requirement: MCP versioning and compatibility

MCP tools SHALL keep their names. A new optional input, additive output key, or
new tool SHALL not change existing tool names or schemas. A changed output
shape SHALL use a new tool name rather than a silent change. A breaking MCP
change SHALL move the server reported version. The tool set SHALL remain the
explicit eighteen tools in this version, with no resources or prompts.

#### Scenario: Additive change keeps the name

- **WHEN** an optional input or new output key is added to a tool
- **THEN** the existing tool name still works and old inputs remain valid

#### Scenario: Adding a tool keeps existing names

- **WHEN** a new tool such as `contents` or `related` is added
- **THEN** existing tool names and schemas remain valid and the new tool is
  additive

#### Scenario: Changed output shape gets a new name

- **WHEN** an output shape changes incompatibly
- **THEN** the change is exposed under a new tool name instead of silently
  changing the existing tool

#### Scenario: First version tool set

- **WHEN** a client lists tools
- **THEN** the eighteen explicit tools are listed and no resources or prompts
  are advertised

### Requirement: Contents tool

The server SHALL expose a read-only `contents` tool taking optional `workspace`.
It SHALL return the contents document in `structuredContent`, matching
`idxr contents --json` key for key and value for value, with `version`,
`command`, `ok`, `workspace`, `folder`, `nodes`, and `error`. It SHALL read the
index only, open no model, apply no egress rule, and write nothing. Tool errors
SHALL cover the same missing, unfilled, older, pending, newer, unknown, and
unreadable cases as HTTP.

#### Scenario: Contents through MCP

- **WHEN** the `contents` tool runs for a configured workspace with an existing
  index
- **THEN** the result has `isError: false` and `structuredContent` matching
  `idxr contents --json`, including workspace, folder, and node tree

#### Scenario: Empty index through MCP

- **WHEN** the workspace has an existing index that holds no file
- **THEN** `structuredContent` has `ok` true and `nodes` as an empty list

#### Scenario: Contents without egress

- **WHEN** the workspace has an unconfirmed remote configuration
- **THEN** the contents tool proceeds without a tool error and sends nothing

#### Scenario: Contents with no index

- **WHEN** the `contents` tool targets a workspace with no index
- **THEN** it returns a tool error with `isError: true`

#### Scenario: Contents with an unfilled or older index

- **WHEN** the index is unfilled or has an older schema version
- **THEN** it returns a tool error with `isError: true` naming the missing or
  unusable index

#### Scenario: Contents with a pending log or newer index

- **WHEN** the index has a pending write-ahead log or was written by a newer
  build
- **THEN** it returns a tool error with `isError: true` naming the conflict

#### Scenario: Contents with an unknown workspace

- **WHEN** the `contents` tool names an unknown workspace
- **THEN** it returns a tool error with `isError: true` naming the workspace

#### Scenario: Contents with an unreadable index

- **WHEN** the index cannot be read for another reason
- **THEN** it returns a tool error with `isError: true` without a secret or
  passage

### Requirement: Contents tool schema and order

The `contents` tool SHALL appear immediately after `workspaces` in the tool
catalog. Its input schema SHALL declare only optional `workspace`. Its output
schema SHALL declare the contents document fields and a recursive node schema
covering folder, file, and section nodes, including `children` arrays. The
tool's text content SHALL be the compact JSON of `structuredContent` when it
supplies no separate readable text.

#### Scenario: Tool order

- **WHEN** a client lists tools
- **THEN** `contents` appears immediately after `workspaces`

#### Scenario: Contents schemas

- **WHEN** a client lists the tools
- **THEN** `contents` has an input schema accepting only optional workspace and
  an output schema describing the document and recursive node tree

#### Scenario: Contents annotations

- **WHEN** a client reads the annotations for `contents`
- **THEN** `readOnlyHint` and `idempotentHint` are true, `destructiveHint` is
  false, and `openWorldHint` is false

#### Scenario: Contents text content

- **WHEN** the `contents` tool succeeds
- **THEN** its text content is the compact JSON of `structuredContent`

### Requirement: Workspace overrides in MCP tools

MCP workspace tools SHALL use the effective settings of the named workspace,
the active workspace when omitted, or the server default workspace. `models`
and `workspaces` SHALL report global models and workspace names and folders
only; global means the top-level configuration with environment variables and
no workspace overrides. The `openWorldHint` for search and index_start SHALL be
true when the effective settings of the global configuration or any workspace
use remote embeddings.

#### Scenario: Search uses workspace overrides

- **WHEN** the `search` tool runs for a workspace with overrides
- **THEN** it uses that workspace's effective search mode, query embedding
  backend and model, and relevance floor, and the tokenizer recorded in the
  index

#### Scenario: Ask uses workspace overrides

- **WHEN** the `ask` tool runs for a workspace with overrides
- **THEN** it uses that workspace's effective search mode, embedding backend
  and model, relevance floor, and re-ranking settings, and the tokenizer
  recorded in the index

#### Scenario: Index start uses workspace overrides

- **WHEN** the `index_start` tool runs for a workspace with overrides
- **THEN** it uses that workspace's effective tokenizer, search mode, embedding
  backend and model, embedding price, and OCR language

#### Scenario: Estimate uses workspace embedding overrides

- **WHEN** the `estimate` tool runs for a workspace with embedding overrides
- **THEN** it uses that workspace's effective embedding model and price

#### Scenario: Doctor uses workspace overrides

- **WHEN** the `doctor` tool runs for a workspace with overrides
- **THEN** the report reflects that workspace's effective folder, search mode,
  embedding backend and model, relevance floor, and egress settings

#### Scenario: Omitted workspace uses the active workspace

- **WHEN** a tool call omits the workspace input and the active workspace has
  overrides
- **THEN** the call uses the active workspace's effective settings

#### Scenario: Server default workspace uses its overrides

- **WHEN** the server starts with a default workspace and a tool call omits the
  workspace input
- **THEN** the call uses that default workspace's effective settings

#### Scenario: Models and workspaces stay global

- **WHEN** the `models` or `workspaces` tool runs while workspaces hold
  overrides
- **THEN** models reports global models and workspaces reports names and
  folders without override objects

#### Scenario: Workspace override makes tools open-world

- **WHEN** the effective settings of any workspace use remote embeddings
- **THEN** the `openWorldHint` for `search` and `index_start` is true

#### Scenario: Egress confirmation follows the workspace

- **WHEN** a workspace override enables remote embeddings and a tool call
  targets that workspace
- **THEN** the existing egress confirmation rule applies to that workspace's
  effective remote settings

#### Scenario: Disabled remote embeddings need no confirmation

- **WHEN** global settings enable remote embeddings and a workspace override
  disables them
- **THEN** a tool call targeting that workspace needs no remote confirmation
  and uses that workspace's egress identity

### Requirement: Related tool

The server SHALL expose a read-only `related` tool taking optional `workspace`, required `path`, and optional `kind`, `heading`, `first_line`, `last_line`, `page`, `char_start`, and `char_end`. It SHALL return the related document in `structuredContent` and list related paths with locator and section as text, or say none were found. It SHALL appear immediately after `citation`. It SHALL read the index only, open no model, apply no egress rule, and write nothing.

#### Scenario: Related through MCP

- **WHEN** the `related` tool runs with a locator matching one stored passage
- **THEN** it returns a tool result with the related document in `structuredContent`, matching the HTTP response document

#### Scenario: Related text content

- **WHEN** the `related` tool finds related notes
- **THEN** its readable text lists each related path with its locator and section

#### Scenario: No related notes text

- **WHEN** the `related` tool finds no related notes
- **THEN** its readable text says that no related notes were found

#### Scenario: Tool order

- **WHEN** a client lists the tools
- **THEN** `related` appears immediately after `citation`

#### Scenario: Workspace override floor

- **WHEN** the selected workspace overrides `search.min_cosine`
- **THEN** the `related` tool applies that effective relevance floor

#### Scenario: Related tool without egress

- **WHEN** the workspace has an unconfirmed remote configuration
- **THEN** the tool proceeds without a tool error, contacts no backend, and sends nothing

#### Scenario: Related tool annotations and schema

- **WHEN** a client lists the tools
- **THEN** `related` declares only the workspace and locator inputs, the related document output, `readOnlyHint` and `idempotentHint` true, `destructiveHint` and `openWorldHint` false

#### Scenario: Related tool writes nothing

- **WHEN** the `related` tool completes
- **THEN** no index, workspace file, configuration, session store, or state file changes

#### Scenario: Related tool errors

- **WHEN** the locator is missing or ambiguous, matches no passage, or the workspace or index cannot be used
- **THEN** the tool returns `isError: true` with a message naming the cause and no secret or passage
