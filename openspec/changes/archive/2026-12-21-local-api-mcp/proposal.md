# Proposal

## Why

Editors, scripts, and agents cannot ask `idxr` without a terminal. Every
command is one-shot and nothing listens. Backlog item 25 asks for a local API
and an MCP server over the same engine, so a client can ask questions, read
citations, manage workspaces and sessions, and control indexing without
launching a screen.

The design keeps the current safety properties. The binding is loopback only,
the server needs a local token, the Host check blocks browser rebinding, and
the egress rule still requires a person in the setup screen to confirm a
configuration that sends data off the machine. Only operations that can send
data use that rule. Local reads and doctor do not. Read calls do not write,
no indexed folder is modified, and logs hold no question, answer, passage, or
secret.

## What Changes

- Add `idxr serve`, a foreground loopback HTTP server with a token kept in
  `<state dir>/api.token`. The server prints its address and the token path,
  never the token value, and serves a versioned `/v1` JSON contract plus
  server-sent events for ask and index progress.
- Add `idxr mcp`, a Model Context Protocol server over standard input and
  standard output. It announces the `tools` capability and exposes the same
  operations through thin adapters over the shared core.
- Add a shared core package that wraps the existing session, ask, search,
  index, conversation, doctor, and configuration code. Both transports use the
  same request rules, error model, limits, workspace selection, and safety
  behavior.
- Cover ask (non-streaming and streamed), search, citation text, index start,
  status, events, and cancel, workspaces, models, filters, sessions,
  bookmarks, doctor, and the embedding estimate.
- Make search and citation locator-aware for every document format, including
  kind, heading, line, paragraph, chapter, page, and character ranges. Add a
  read-only index lookup by path and locator.
- Record the last completed index run time and expose a read-only lock probe
  for index status. Neither changes the index schema.
- Keep the existing command JSON documents inside results, add a stable `/v1`
  path and health API version, and move breaking changes to `/v2`. The `session`
  key already exists on the ask document; `session_saved` is the new key.
- Reuse the existing egress confirmation, secret redaction, session store
  bounds, index lock, and doctor checks. No API call records an egress
  confirmation.
- Update README, command help, tests, and fixtures. No new Go dependency is
  needed; the HTTP server, JSON-RPC transport, and server-sent event encoder
  use the standard library.

## Capabilities

### New Capabilities

- `local-api`: the shared API core, the `serve` command, loopback and token
  security, Host and origin checks, scoped egress refusal, privacy rules,
  versioned JSON and streaming contracts, workspace and session lifecycle,
  index run registry, limits, and error model.
- `mcp-server`: the `mcp` command, the standard input and output JSON-RPC
  transport, tool catalog and schemas, annotations, progress notifications,
  tool and protocol errors, and instructions.

### Modified Capabilities

None. `headless-commands` covers the existing one-shot commands; `serve` and
`mcp` are long-running servers defined by the two new capabilities.

## Impact

- `internal/api`: shared service, request and result types, validation, error
  codes, limits, index run registry, conversation store lifecycle, and
  adapters to the existing session, ask, search, index, conversation, doctor,
  and config packages.
- `internal/httpapi`: loopback binding check, token file loading and rotation
  rules, bearer and Host checks, JSON decoding, server-sent event writing, and
  privacy-preserving access logs.
- `internal/mcp`: line-delimited JSON-RPC transport, initialize handshake,
  tool schemas, annotations, tool calls, and progress notifications.
- `internal/index`: read-only chunk lookup by path and locator, a sidecar file
  recording the last completed index time, a public estimate helper, and a
  read-only lock state probe that ignores this process's own locks. The index
  schema does not change.
- `internal/ask`, `internal/search`, `internal/conversation`, `internal/doctor`,
  and `internal/session`: reuse existing behavior and extract shared question
  cleaning without changing CLI output or status codes.
- `cmd/idxr`: `serve` and `mcp` subcommands, flags, help, exit statuses, and
  wiring to the shared core.
- Tests and fixtures for token mode, token path refusal, rotation, loopback
  and Host refusal, scoped egress refusal, ask outcome mapping, stream
  cancellation and partial answers, index status and locks, citation lookup,
  session save failure, MCP pipes and standard output purity, race checks, and
  fuzz decoders. README and help updates.
- No configuration version, index schema version, session store version, or
  Go module dependency change is required.
