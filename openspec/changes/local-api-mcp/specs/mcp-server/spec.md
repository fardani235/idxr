# Spec Delta

## ADDED Requirements

### Requirement: MCP entry point and standard input and output transport

The tool SHALL provide `idxr mcp` with an optional `--workspace` flag. It
SHALL speak the Model Context Protocol (MCP) over standard input and standard
output using one JSON-RPC message per line. Standard output SHALL carry
protocol messages only and every log or diagnostic line SHALL go to standard
error. The parent process SHALL start and stop it.

#### Scenario: Protocol messages and logs stay separate

- **WHEN** a client exchanges initialize, tools/list, and tools/call messages
  with `idxr mcp` over pipes
- **THEN** standard output holds only protocol JSON messages and diagnostics
  appear on standard error

#### Scenario: Default workspace

- **WHEN** `idxr mcp --workspace notes` starts and a tool call omits workspace
- **THEN** the call uses `notes`, while a tool call may name another configured
  workspace

### Requirement: MCP startup and exit

`idxr mcp` SHALL refuse to start when the state directory is inside a
configured workspace folder. It SHALL stop handling messages, cancel active
work, and close open state on shutdown, then exit with status 130 on an
interrupt or 143 on a termination signal.

#### Scenario: State directory inside a workspace folder

- **WHEN** the resolved state directory is inside a configured workspace folder
- **THEN** startup fails naming the state directory rule

#### Scenario: Interrupt

- **WHEN** the process receives an interrupt or termination signal
- **THEN** it stops handling messages, cancels active work, closes open state,
  and exits with the signal status

### Requirement: Initialization and capabilities

The server SHALL implement the MCP initialize lifecycle and announce
`serverInfo` with the name `idxr`, the build version, and the protocol version
it implements. It SHALL advertise the `tools` capability only and SHALL NOT
advertise `resources` or `prompts` in this version. It SHALL implement
`tools/list` and `tools/call` and SHALL return a protocol error for an unknown
method or invalid parameters.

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
endpoints and SHALL reuse the existing session, ask, search, index,
conversation, doctor, and configuration behavior. A tool call SHALL take an
optional workspace name, use the active workspace by default, refuse a folder
field, and use the same safety rules, limits, error mapping, and no-write or
egress behavior as the HTTP API.

#### Scenario: Same result through both transports

- **WHEN** the same ask, search, or session read runs through an HTTP endpoint
  and its MCP tool
- **THEN** both use the same core behavior, workspace selection, and limits

#### Scenario: Unconfirmed egress through MCP

- **WHEN** a tool call opens a workspace whose remote configuration was not
  confirmed in the setup screen
- **THEN** the call returns a tool error with the setup sentence, sends
  nothing, and records no confirmation

#### Scenario: A folder argument

- **WHEN** a tool call supplies a folder field
- **THEN** it fails as invalid input and performs no operation

### Requirement: Workspace, search, and citation tools

The server SHALL expose `workspaces` (no input) returning the workspace list
and active workspace; `search` with `question` and optional `workspace`
returning passages and citations without a model; and `citation` with optional
`workspace`, required `path`, and optional `first_line`, `last_line`, or
`page` returning the passage text and locator. These tools SHALL be read-only.

#### Scenario: Search calls no model

- **WHEN** the `search` tool runs with a question
- **THEN** it returns passages and citations without a model call and without
  storing a conversation

#### Scenario: Citation lookup

- **WHEN** the `citation` tool names a stored path and line range or page
- **THEN** it returns the passage text and its locator, or a tool error when
  the index no longer holds it

### Requirement: Ask tool

The `ask` tool SHALL accept `question`, optional `workspace`, and optional
`session`, and SHALL return the answer, citations, cost, outcome, session id,
and saved status. With a session it SHALL continue that stored conversation;
without one it SHALL write nothing.

#### Scenario: Ask with and without a session

- **WHEN** the `ask` tool runs without a session and again with a session id
- **THEN** the first returns an empty session and saved status false, and the
  second continues the stored conversation, appends the exchange, and reports
  the session id and saved status

### Requirement: Index tools

The server SHALL expose `index_status` (read) with optional `workspace`
returning the last summary and active run; `index_start` with optional
`workspace` returning the run id and start time, or a conflict when one is
active; and `index_cancel` with optional `workspace` returning whether a run
was cancelled. Index polling and cancellation SHALL use the same registry and
cross-process lock behavior as the HTTP API.

#### Scenario: Start returns at once

- **WHEN** the `index_start` tool runs for a workspace with no active run
- **THEN** it returns the run id and start time without waiting for the run to
  finish

#### Scenario: Start conflict

- **WHEN** `index_start` runs while this server already has an active run for
  the workspace
- **THEN** it returns a conflict error and the active run continues

#### Scenario: Status and cancel

- **WHEN** `index_status` polls an active run and `index_cancel` is called
- **THEN** status reports the active phase and counts, cancel reports whether a
  run was cancelled, and status then reports no active run after it stops

### Requirement: Session tools

The server SHALL expose `sessions` with optional `workspace` and optional
`all` returning stored sessions; `session_get` with required `id` returning the
session and exchanges; and `session_delete` with required `id` removing
exchanges and bookmarks only. Session deletion SHALL ask no confirmation
prompt and SHALL rely on the client to ask its user.

#### Scenario: List and get sessions

- **WHEN** `sessions` runs for a workspace or with all true, then `session_get`
  names an id
- **THEN** both return the same session fields as the stored sessions and
  exchanges

#### Scenario: Delete a session

- **WHEN** `session_delete` names an existing session
- **THEN** it returns confirmation that the session was removed and removes no
  file or note

### Requirement: Bookmark tools

The server SHALL expose `bookmarks` with optional `workspace` returning
bookmarks and `bookmark_toggle` with required `session` and `exchange` and
optional `citation` reporting whether the bookmark was added or removed.

#### Scenario: Toggle a bookmark

- **WHEN** `bookmark_toggle` runs twice for the same session, exchange, and
  citation
- **THEN** the first reports added and the second reports removed

### Requirement: Doctor, model, filter, and estimate tools

The server SHALL expose `doctor` (read) with optional `workspace` returning the
checks; `models` (read, no input) returning configured models and limits
without a key value or model service call; `filters` (read, no input)
returning the query syntax; and `estimate` (read) with optional `workspace`
returning the embedding estimate. These tools SHALL not start an index run or
write state.

#### Scenario: Doctor through MCP

- **WHEN** the `doctor` tool runs for a workspace
- **THEN** it returns the existing checks with name, status, detail, and hint

#### Scenario: Models without secrets

- **WHEN** the `models` tool runs with configured backends and keys
- **THEN** it returns names, limits, and key presence without a key value and
  without contacting a model service

#### Scenario: Estimate through MCP

- **WHEN** the `estimate` tool runs for a workspace
- **THEN** it returns tokens, time, and cost when a price is set, with no index
  run and no state write

### Requirement: Tool schemas and content

Every tool SHALL declare an `inputSchema` and an `outputSchema` in JSON Schema.
The `ask` and `search` results SHALL also appear in `structuredContent` so a
client can read citations as data. The text content SHALL hold the answer with
its numbered sources as a person would read it. A tool call with missing,
unknown, or out-of-range input SHALL fail as invalid input before any work.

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
  out-of-range field
- **THEN** the call fails as invalid input and performs no operation

### Requirement: Tool annotations

The server SHALL set `readOnlyHint: true` only for tools that only read.
`ask` SHALL set `readOnlyHint: false` because it may call a model or write a
session. `session_delete` SHALL set `destructiveHint: true` and
`idempotentHint: false`. `index_start` SHALL set `idempotentHint: false`.
`openWorldHint` SHALL be false for local-only read tools, true for `ask`, true
for `index_start` when the embedding backend is remote, and true for `search`
only when the query embedding is remote.

#### Scenario: Read-only annotation

- **WHEN** a client reads the annotations for a read-only tool such as
  `workspaces`, `search`, or `doctor`
- **THEN** `readOnlyHint` is true and the tool performs no write

#### Scenario: Ask is not read-only

- **WHEN** a client reads the annotations for `ask`
- **THEN** `readOnlyHint` is false

#### Scenario: Destructive session delete

- **WHEN** a client reads the annotations for `session_delete`
- **THEN** `destructiveHint` is true and `idempotentHint` is false

#### Scenario: Index start is not idempotent

- **WHEN** a client reads the annotations for `index_start`
- **THEN** `idempotentHint` is false and `openWorldHint` reflects a remote
  embedding backend

#### Scenario: Search open-world only with remote embeddings

- **WHEN** a client reads the `search` annotation with local and then with
  remote query embeddings
- **THEN** `openWorldHint` is false for local embeddings and true for remote
  embeddings

### Requirement: MCP progress and answer behavior

MCP SHALL have no token stream for a tool result; the `ask` tool SHALL return
the final answer. `index_start` SHALL return at once. When the client supplies
a progress token, the server SHALL send `notifications/progress` with the same
phase and count fields as the HTTP index stream until the run ends.
`index_cancel` SHALL stop the run and `index_status` SHALL report the last
summary.

#### Scenario: Ask returns the final answer

- **WHEN** the `ask` tool is called
- **THEN** it returns once with the final answer and does not emit token
  notifications

#### Scenario: Index progress notifications

- **WHEN** `index_start` is called with a progress token
- **THEN** the server sends progress notifications for the run and stops them
  when the run ends or is cancelled

#### Scenario: Cancel stops progress

- **WHEN** `index_cancel` cancels the active run
- **THEN** progress notifications for that run stop and `index_status` reports
  the last summary

### Requirement: Tool and protocol errors

A tool error SHALL return `isError: true` and a text line that names the cause.
A refusal a person must act on, including an unconfirmed remote configuration,
SHALL be a tool error carrying the setup sentence, not a JSON-RPC protocol
error. Unknown methods, invalid JSON-RPC parameters, and unknown tool names
SHALL be JSON-RPC protocol errors. Tool errors SHALL carry no secret or
unrequested passage text.

#### Scenario: Egress refusal is a tool error

- **WHEN** an `ask` or index tool call hits an unconfirmed remote configuration
- **THEN** the result has `isError: true` with the setup sentence and is not a
  JSON-RPC protocol error

#### Scenario: Unknown tool

- **WHEN** a client calls a tool name that is not listed
- **THEN** the server returns a JSON-RPC protocol error

#### Scenario: Invalid parameters

- **WHEN** a JSON-RPC `tools/call` request has invalid parameters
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

MCP tools SHALL keep their names. A new optional input or additive output key
SHALL not change the tool name. A changed output shape SHALL use a new tool
name rather than a silent change. A breaking MCP change SHALL move the server
reported version. The tool set SHALL remain the explicit sixteen tools in this
version, with no resources or prompts.

#### Scenario: Additive change keeps the name

- **WHEN** an optional input or new output key is added to a tool
- **THEN** the existing tool name still works and old inputs remain valid

#### Scenario: Changed output shape gets a new name

- **WHEN** an output shape changes incompatibly
- **THEN** the change is exposed under a new tool name instead of silently
  changing the existing tool

#### Scenario: First version tool set

- **WHEN** a client lists tools
- **THEN** the sixteen explicit tools are listed and no resources or prompts
  are advertised
