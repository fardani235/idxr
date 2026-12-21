# Proposal

## Why

Search and OCR settings are global today: tokenizer, search mode, embedding
backend and model, relevance floor, re-ranking, embedding price, and OCR
language apply to every workspace. A machine with several workspaces often
needs different choices, such as `unicode` or `trigram` keywords and Indonesian
OCR for a legal workspace while an English technical workspace uses the English
tokenizer and a different embedding model. Switching the global setting would
affect every other workspace.

## What Changes

- Workspace entries in the configuration file may carry optional `search` and
  `ocr` sections with overrides for:
  - `search.mode`, `search.embedding_backend`, `search.embedding_model`,
    `search.remote_embedding_model`, `search.tokenizer`, `search.rerank`,
    `search.min_cosine`, and `search.embedding_price_per_million`;
  - `ocr.language`.
- Omitted, empty, and empty-string keys inherit the global setting. Null
  sections and keys are refused. Explicit values, including `0` and `"off"`,
  override the global setting for that workspace.
- Effective settings apply the selected workspace's overrides after the global
  configuration file and before environment variables and flags.
- A folder given for one run uses global settings, not a workspace override.
- Every consumer of effective settings uses the selected workspace's overrides:
  commands, terminal sessions, doctor, HTTP API, and MCP server, including an
  omitted workspace that resolves to the active or server default workspace.
- Workspace overrides are validated with the same rules as global settings.
  An invalid override refuses the configuration and names the workspace and
  setting.
- `idxr config` shows the effective values for the selected workspace.
  `idxr config set` writes global settings and preserves workspace overrides.
  Every workspace `--json` document and `idxr config --json` include the stored
  workspace override objects, omitting empty objects.
- Per-workspace overrides are edited in the configuration file in this change;
  no new workspace settings subcommand is added.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `configuration`: add workspace override sections, validation, effective
  precedence, display, and save preservation.
- `workspaces`: workspace entries carry optional search and OCR overrides,
  workspace selection applies them, and workspace listing and terminal
  switching preserve and use them.
- `corpus-indexing`: indexing, search, and embedding use the effective
  workspace settings and existing per-folder rebuild rules.
- `ocr-scanned-pdfs`: OCR uses the effective workspace language and existing
  re-OCR rules.
- `local-api`: workspace-scoped requests use effective workspace settings while
  models and workspaces stay global.
- `mcp-server`: workspace-scoped tools use effective workspace settings, and
  open-world annotations account for workspace remote embeddings.

## Impact

- Affects `internal/config` workspace schema, normalization, effective
  settings resolution, configuration loading/saving, and config documents.
- Affects `internal/session`, `internal/doctor`, `internal/api`, `internal/mcp`,
  and the terminal workspace switch and setup paths where effective settings
  are selected or saved.
- Reuses existing index metadata and rebuild rules for tokenizer, embedding
  model, and OCR language. No index schema change and no configuration version
  bump are required.
- Updates README, configuration examples, and tests.
