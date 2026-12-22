# Proposal

## Why

A cited passage is useful as a starting point, not only as a support for one
answer. Today a reader who wants the notes nearest to that passage must type a
new question or guess filters. The index already stores the embeddings, section
metadata, and locators needed to find nearby passages. A read-only related
operation makes that material reachable in the terminal, scripts, the HTTP
application programming interface (API), and the Model Context Protocol (MCP)
server without contacting a model or sending anything.

## What Changes

- Add a read-only related notes operation. Given a workspace and the locator of
  one stored passage, it SHALL return up to 6 other files' best passages
  related to the cited passage, one passage per file, in rank order, and
  exclude the cited file.
- When the cited passage has a stored vector for the index's recorded embedding
  model, rank other passages by cosine similarity and apply the workspace's
  effective relevance floor. Do not embed the passage or contact any model or
  embedding backend.
- When no stored vector is usable for the cited passage, or the index has no
  usable embeddings, fall back to keyword matching from the cited passage's
  text with the index's tokenizer. Return the mode and a notice when fallback
  was used.
- Add a terminal related screen opened from a selected citation or the source
  view. It lists related paths with their section or locator, supports
  navigation, opens a related passage in the source view, and returns to the
  citation it came from.
- Add the headless `idxr related` command with the locator fields of a citation
  and `--json`. Add `POST /v1/related` with the citation locator fields. Add the
  read-only `related` MCP tool.
- Add the related JSON document with the source passage and ordered related
  entries, including the passage text and every locator field.
- Keep the operation local and read-only: no index run, no model client, no
  egress confirmation, no writes, and no configuration or index schema change.

## Capabilities

### New Capabilities

- `related-notes`: finds related notes for a stored passage from stored vectors
  or keyword fallback, defines the related document and failure behavior, and
  covers the terminal related screen and the `idxr related` command.

### Modified Capabilities

- `cited-chat`: include the related screen in the mouse-wheel scrolling rule.
- `configuration`: `related` joins the commands that refuse `--folder` and
  ignore `IDXR_FOLDER`.
- `headless-commands`: add `related` to the non-interactive entry points,
  machine-readable output, and the commands that open no model and send
  nothing.
- `local-api`: add the `POST /v1/related` read endpoint, its failure mapping,
  and its place in the existing local-read lists.
- `mcp-server`: add the read-only `related` tool, update the workspace-scoped
  tool list, and keep the explicit tool set versioned.
- `workspaces`: include `related` in workspace selection and in the rule that
  a workspace and a folder are not mixed by a run.

## Impact

- New related lookup and ranking behavior in `internal/search` and `internal/index`
  using existing vectors, sections, and locators. No index schema or
  configuration version change.
- `internal/api`, `internal/httpapi`, and `internal/mcp` gain the related
  operation and document; `internal/tui` gains the related screen and citation
  action; `cmd/idxr` gains the `related` command and help.
- Updates README, command help, and specifications. No new dependency, no new
  configuration setting, and no change to existing search, ask, citation, or
  egress behavior. Adding `related` to command dispatch means a folder whose
  first argument is literally `related` is opened as `./related`, following
  the existing command-name exception rule.
