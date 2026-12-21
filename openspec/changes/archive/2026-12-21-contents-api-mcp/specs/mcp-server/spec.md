# Spec Delta

## ADDED Requirements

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

## MODIFIED Requirements

### Requirement: Shared core and workspace selection

MCP tools SHALL be thin wrappers over the same shared core as the HTTP
endpoints and SHALL reuse the existing contents, session, ask, search, index,
conversation, doctor, and configuration behavior. Workspace-scoped tools SHALL
accept optional `workspace` and use the active workspace by default. A folder
input SHALL be refused. Local reads SHALL not apply the egress rule; ask,
search, and index start SHALL use it.

#### Scenario: Same result through both transports

- **WHEN** the same ask, search, contents, or session read runs through an HTTP
  endpoint and its MCP tool
- **THEN** both use the same core behavior, workspace selection, limits, and
  result documents

#### Scenario: Workspace-scoped and non-workspace tools

- **WHEN** a client lists tool inputs
- **THEN** `contents`, `search`, `ask`, `citation`, `index_status`,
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

### Requirement: MCP versioning and compatibility

MCP tools SHALL keep their names. A new optional input, additive output key, or
new tool SHALL not change existing tool names or schemas. A changed output
shape SHALL use a new tool name rather than a silent change. A breaking MCP
change SHALL move the server reported version. The tool set SHALL remain the
explicit seventeen tools in this version, with no resources or prompts.

#### Scenario: Additive change keeps the name

- **WHEN** an optional input or new output key is added to a tool
- **THEN** the existing tool name still works and old inputs remain valid

#### Scenario: Adding a tool keeps existing names

- **WHEN** a new tool such as `contents` is added
- **THEN** existing tool names and schemas remain valid and the new tool is
  additive

#### Scenario: Changed output shape gets a new name

- **WHEN** an output shape changes incompatibly
- **THEN** the change is exposed under a new tool name instead of silently
  changing the existing tool

#### Scenario: First version tool set

- **WHEN** a client lists tools
- **THEN** the seventeen explicit tools are listed and no resources or prompts
  are advertised
