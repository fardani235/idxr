# Proposal

## Why

The index already knows the workspace tree: folders, files, kinds, statuses,
pages, and Markdown sections. `idxr contents` and the terminal contents screen
show it, but agents using the HTTP API or MCP server cannot browse the tree
before searching. They must guess file paths and headings, which makes search
and citation less reliable.

## What Changes

- Add `GET /v1/contents` to the local HTTP API. It returns the contents JSON
  document of a workspace, using the existing read-only index checks and
  workspace selection.
- Add a read-only MCP tool named `contents` with an optional `workspace`
  input. It returns the same contents document in `structuredContent`.
- Keep the existing tree shape: folders, files with kind, status, pages, and
  Markdown sections with their locators. The document uses the existing
  `version`, `command`, `ok`, `workspace`, `folder`, `nodes`, and `error`
  keys.
- Update the MCP tool catalog from sixteen to seventeen tools, its schemas,
  annotations, help text, and documentation.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `local-api`: add the contents read endpoint and its read-only, error, and
  workspace behavior.
- `mcp-server`: add the `contents` tool and update the explicit tool set to
  seventeen tools.

## Impact

- Affects `internal/api` contents service and document types, `internal/httpapi`
  routes, and `internal/mcp` tool catalog and schemas.
- Reuses `internal/contents` and the read-only `index.Store.Outline` path. No
  index schema change, model call, egress rule change, or write operation.
- Affects README, server help, MCP tests, API tests, and documentation tests.
