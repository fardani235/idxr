# Spec Delta

## ADDED Requirements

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

## MODIFIED Requirements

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
