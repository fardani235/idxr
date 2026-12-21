# Spec Delta

## ADDED Requirements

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
