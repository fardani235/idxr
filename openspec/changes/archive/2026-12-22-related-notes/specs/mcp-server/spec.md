# Spec Delta

## ADDED Requirements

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

## MODIFIED Requirements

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
