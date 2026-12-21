# Design

## Context

See `proposal.md` for motivation. `internal/index.Store.Outline` returns every
indexed file with its kind, status, pages, and Markdown sections.
`internal/contents.Build` turns that into the tree and JSON nodes used by the
terminal contents screen and `idxr contents`. The local API already has a
read-only `openIndex` path used by citation and estimate reads. MCP tools are
thin adapters over `internal/api`.

The local API and MCP server currently expose no contents operation, and their
documentation and tests assert a sixteen-tool MCP catalog.

## Goals / Non-Goals

**Goals:**

- Add `GET /v1/contents` and an MCP `contents` tool over one shared service
  method.
- Reuse the existing contents document keys and tree shape.
- Use the existing workspace selection, read-only index checks, and error
  mapping.
- Update the explicit MCP tool set to seventeen tools and keep all docs and
  tests aligned.

**Non-Goals:**

- Add a depth parameter or a partial tree response.
- Change `idxr contents` or the terminal contents screen.
- Change the index schema, indexing, search, model clients, or egress rules.
- Add MCP resources or prompts.

## Decisions

### Reuse the existing contents document

`GET /v1/contents` SHALL return the same document as `idxr contents --json`,
key for key and value for value: `version` 1, `command` (`contents`), `ok`,
`workspace`, `folder`, `nodes`, and `error`. `nodes` and every folder or file
`children` list are always lists, including when empty. A success has
`ok: true` and `error: ""`. Errors use the standard API error envelope and
status mapping, not a 200 document with `ok: false`.

The tree nodes keep the command's shape: folders carry `path`, `files`,
`sections`, and `children`; files carry `path`, `kind`, `status`, `pages`, and
`children`; sections carry `file`, `heading`, `first_line`, `last_line`, and
`page`. Only Markdown files have section nodes.

This keeps one tree contract for the CLI, HTTP, and MCP. A separate simplified
API document would duplicate the node shape and make clients handle two
formats.

### Add one read-only service method

Add `Service.Contents(ctx, WorkspaceRequest) (ContentsDocument, string, *Error)`
in `internal/api`. It resolves the workspace with the existing target logic,
opens the index with `openIndex` (immutable read-only open, no lock, no model,
no egress), calls `store.Outline(ctx)`, and builds the nodes with
`contents.Build(files).Document()`.

Missing, unfilled, and older-schema indexes map to `no_index` 404; a pending
write-ahead log, a newer index, or an index changed while it is read maps to
`conflict` 409; other read failures map to `internal` 500 through
`readFailure`; an ended context maps to the existing timeout, cancellation, or
stopping error. Workspace resolution failures from `target` map to
`not_found` 404 for no configuration, no workspace, an unknown name, or a
folder that cannot be resolved, and to `conflict` 409 when the folder contains
idxr's own state, cache, or configuration directory. No new safety path is
introduced. The CLI command keeps its existing detailed messages and behavior.

### Add `GET /v1/contents`

Register the route with `workspaceQuery`, so it accepts only an optional
`workspace` query parameter and no body. The existing query helper also refuses
unknown parameters, a repeated `workspace`, and a malformed query string with
400 `bad_request`. The handler calls the service method, sets the access-log
workspace, and responds with 200 or the standard error envelope. The route
table, `idxr serve --help` route list, README HTTP route table, and tests gain
the endpoint.

### Add the `contents` MCP tool

Place `contents` in the catalog immediately after `workspaces`, before `search`,
so an agent can discover the tree before searching. Input is only optional
`workspace`. The result returns the full contents document in
`structuredContent`; with no readable text supplied, the existing server emits
the compact JSON as text content.

Annotations are `readOnlyHint: true`, `idempotentHint: true`,
`destructiveHint: false`, and `openWorldHint: false`. The output schema
declares the contents document fields and a recursive node schema for folder,
file, and section nodes, using `$defs`/`$ref` for `children`. The tool count
becomes seventeen, so the versioning requirement, shared workspace-tool
enumeration, README HTTP route and tool tables, server help, and catalog tests
are updated together. Existing tool names and schemas remain unchanged.

## Risks / Trade-offs

- **Large workspaces produce large contents responses.** → The API reuses the
  existing full outline, as `idxr contents --json` does. There is no response
  cap or depth option in this change; a later change can add a depth parameter
  if clients need partial trees.
- **API and CLI error wording differs.** → The API keeps its error envelope and
  status mapping while the CLI keeps its detailed sentences. Both read the same
  index data and write nothing.
- **Adding a tool changes documented counts and tests.** → Update the catalog,
  MCP versioning requirement, README, help, and all tool-list assertions in the
  same change. Existing tool names and schemas remain unchanged.

## Migration Plan

This is an additive API and MCP change. No index schema, configuration, or
stored data migration is needed. Rollback removes the route, service method,
tool, and documentation updates; no state is left behind.

## Implementation Decisions

Decided while applying the change, where the design left a choice open.

- **A read that succeeds across a write is a conflict too.** `readFailure`
  maps a changed index to `conflict` only when the read failed. The read is
  an immutable open that takes no lock, so a read can also succeed while a
  run writes the file, and its rows are then not known to be the index at one
  moment. The spec says an index changed while it is read SHALL return 409,
  so `Service.Contents` also asks `store.Changed()` after a successful
  outline read and returns the same `conflict`. It costs one `Lstat`. Without
  it, a file touched, replaced, or given a write-ahead log during the read
  returned 200. `Citation` and `Estimate` are unchanged: they are outside
  this change.
- **One test seam.** `Service.SetReadingForTest` sets a function called after
  the index is opened and before the outline is read, as `SetAskingForTest`
  does for ask. It is how the tests write the index during a read, and how
  they show that a refused request read no index.
- **The API has its own document type.** `api.ContentsDocument` has the keys
  of the command's `contentsDocument` in the same order, and the nodes come
  from the same `contents.Build(files).Document()`. `idxr contents` is not
  changed. `TestAPIDocumentsHoldTheCommandKeys` keeps the keys equal, and
  `TestContentsThroughTheAPIAndMCPIsTheCommandsDocument` the values.
- **The node schema is one of three.** The MCP output schema defines
  `folder`, `file`, and `section` under `$defs`, each with its own keys, all
  required, and `type` limited to its one value; `node` is `oneOf` the three,
  and `nodes` and every `children` are arrays of `node`. A test validates a
  real result against the schema and checks that malformed documents fail.
- **Index states the design does not name keep the mapping of `openIndex`.**
  A database with no idxr tables is `no_index`; a file that is not a database
  is `internal`; an index path that is a symbolic link is not followed and is
  `no_index`.
- **`HEAD /v1/contents` is the `GET` without a body.** The router answers
  `HEAD` for every `GET` route, with the token required. It is left as it is
  for all routes; `POST`, `PUT`, `PATCH`, and `DELETE` are 405.
- **Route and help order.** `GET /v1/contents` follows `GET /v1/workspaces`
  in the route list, the README table, and `idxr serve --help`, as the tool
  follows `workspaces` in the catalog.

## Open Questions

None.
