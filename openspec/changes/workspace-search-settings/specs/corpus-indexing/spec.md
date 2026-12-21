# Spec Delta

## ADDED Requirements

### Requirement: Workspace effective settings drive indexing and search

Indexing, search, and embedding for a workspace SHALL use that workspace's
effective tokenizer, search mode, embedding backend and model, embedding
price, relevance floor, and re-ranking. "Configured" in the existing
requirements SHALL mean the effective setting of the selected workspace.
Changing an override SHALL trigger the existing keyword rebuild, re-embedding,
or estimate rules for that workspace's folder only. A folder-only run SHALL
use global settings.

#### Scenario: Workspace tokenizer override rebuilds that folder

- **WHEN** a workspace tokenizer override changes to `unicode`
- **THEN** the next indexing run rebuilds the keyword index for that workspace's
  folder without reading the corpus again, and other workspaces are unchanged

#### Scenario: Workspace embedding override re-embeds that folder

- **WHEN** a workspace embedding model override changes
- **THEN** the next indexing run re-embeds that workspace's folder and leaves
  other workspaces unchanged

#### Scenario: Estimate uses workspace embedding overrides

- **WHEN** an estimate runs for a workspace with embedding model or price
  overrides
- **THEN** it uses that workspace's effective embedding model and price

#### Scenario: Search uses workspace overrides

- **WHEN** search runs for a workspace with search mode, query embedding model,
  or relevance floor overrides
- **THEN** it uses those effective settings and the tokenizer recorded in the
  index, and re-ranking is not used

#### Scenario: Ask uses workspace overrides

- **WHEN** ask runs for a workspace with search mode, embedding model,
  relevance floor, or re-ranking overrides
- **THEN** it uses those effective settings and the tokenizer recorded in the
  index

#### Scenario: Folder-only run uses global settings

- **WHEN** a folder-only run targets a folder that a workspace also names
- **THEN** it uses global settings, and the next workspace run uses the
  workspace overrides and applies the existing rebuild, re-embedding, or
  re-OCR rule if effective settings differ
