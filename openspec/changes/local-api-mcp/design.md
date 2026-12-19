# Design

## Context

See `proposal.md` for the motivation and the specs for required behavior.
The proposed design lives in `~/Documents/idxr-local-api-and-mcp.md`.

Today `idxr` has two front ends: the terminal interface and the one-shot
commands. Both start through `internal/session.Open`, which resolves the
workspace, checks the folder, enforces the egress confirmation rule, opens the
index, and builds the model clients. `internal/ask` answers through
`Service.Answer`, `internal/search` searches with filters and models,
`internal/index` runs and reports indexing, `internal/conversation` stores
sessions and bookmarks, `internal/doctor` builds the report, and `cmd/idxr`
renders the JSON documents for `ask`, `index`, `doctor`, and `sessions`.

The command documents use version 1. The session store and index schema already
have their own migrations, and the configuration file is at version 2. The new
work is a protocol layer over those pieces, not a second engine.

## Goals / Non-Goals

**Goals:**

- Run one shared service core and expose it through a loopback HTTP server and a
  standard input and output MCP server.
- Keep the existing safety behavior in one place: folder checks, egress
  confirmation, secret redaction, no writes inside indexed folders, and no
  secrets in logs or responses.
- Keep the `/v1` contract stable and reuse existing command JSON fields and
  document versions.
- Bound bodies, questions, concurrency, index runs, and answer lifetimes; make
  cancellation and failure behavior explicit.
- Avoid a new Go dependency and avoid schema, configuration, or session store
  migrations.

**Non-Goals:**

- A hosted service, accounts, tenancy, multi-user access, TLS termination, or
  a non-loopback bind address.
- Writing configuration, syncing mail, running the evaluation suite, or cache
  maintenance through the API or MCP.
- File export endpoints; an export returns text and the client writes it.
- Recording an egress confirmation from a token or an API call.
- Adding MCP resources or prompts in the first version.
- Adding a Unix socket transport, automatic token rotation command, or an
  endpoint that exposes the full effective configuration.
- Changing the `ask`, `index`, `doctor`, or `sessions` command behavior.

## Decisions

### D1. Packages and dependency direction

Add three packages:

- `internal/api` owns the shared service, request and result documents, request
  validation and cleaning, error codes, limits, the index run registry, session
  store lifecycle, and workspace resolution. It calls the existing packages
  and does not import HTTP or MCP.
- `internal/httpapi` owns the loopback listener check, token handling, bearer
  and Host checks, request body decoding, server-sent event writing, and the
  access log. It translates HTTP requests into core calls.
- `internal/mcp` owns the line-delimited JSON-RPC transport, initialize and
  capability negotiation, tool listing, input and output schemas, annotations,
  tool calls, and progress notifications. It translates tool calls into the
  same core calls.

`cmd/idxr` adds the `serve` and `mcp` subcommands and wiring. The MCP package
depends on the core, not on the HTTP package, and the core depends on neither
transport. The standard library provides `net/http`, `encoding/json`, and
server-sent event encoding, so no new module dependency is added.

### D2. Accepting requests and the document contract

The core rejects unknown request fields and trailing JSON values, and it
enforces the 64 KiB body limit before decoding. Workspace selection is by name
only. The active workspace is the default, and an unknown workspace returns
`not_found`. A `folder` field is refused as `bad_request`; a folder override is
not part of the API contract.

The health document keeps `"api": "1"`. Existing command documents keep
`"version": 1` and their existing keys. New keys, such as `session` and
`session_saved` on an ask result, are additive. Error responses use
`{"error":{"code":"...","message":"...","details":{...}}}`. Times are RFC 3339
strings in local time with their offset, matching the existing documents.

The API reuses the `ask` question cleaning and bounds: control characters other
than newline and tab and invisible direction marks are removed, and the cleaned
question must be 1 to 2000 characters. An invalid question is `bad_request`
(400). The 64 KiB body bound applies before parsing. The same cleaning helper is
shared with the CLI without changing CLI output or status codes.

### D3. Loopback listener, token, and Host checks

`serve` accepts only a loopback literal and port, or a host name whose every
resolved address is loopback. It refuses `0.0.0.0`, `::`, public addresses, and
any host name that resolves to a non-loopback address. The default is
`127.0.0.1:0`; port 0 lets the operating system choose a free port, and the
bound address is printed to standard error. The server prints no standard
output, does not daemonize, and exits with the interrupt status used by the
other commands.

The token path defaults to `<state dir>/api.token` and may be overridden with
`--token-file`. If the file is missing, `serve` creates it with 32 random bytes
encoded as base64url without a newline, with mode 0600 in a directory created
with mode 0700. If the file exists, it must be a regular file with no group or
other permission bits; otherwise startup fails naming the path and never the
value. A missing or wrong token returns 401 `unauthorized`; comparison is
constant time. `GET /v1/health` is the only route without a token. Rotation is
manual: stop the server, delete the file, and start it again.

Every request, including health and preflight requests, passes the Host check.
The accepted `Host` values are `127.0.0.1:<port>`, `localhost:<port>`, and
`[::1]:<port>` for the bound port. Another Host value is refused before any
handler runs. The server sends no cross-origin resource sharing headers and
does not answer a preflight request, so a browser page cannot read a response.

Both `serve` and `mcp` refuse to start when the state directory is inside a
configured workspace folder, matching the existing state-directory rule. The
check uses resolved paths.

### D4. Egress, privacy, and write boundaries

Every operation that opens a workspace goes through `internal/session.Open`
with the same configuration, folder, and workspace selection as the commands.
The core never sets `Confirmed` and never writes a confirmation record. An
unconfirmed configuration that sends data off the machine maps to 403
`forbidden_egress` with the setup sentence; nothing leaves the machine. The
refusal names the workspace and folder when useful, but not the recipient or
another secret.

Responses never carry an API key, a mail password, a keyring value, or a
session secret. The access log records method, path, status, duration,
workspace name, and byte counts only. It records no question, answer, passage,
Authorization header, token, or request body. Error messages may name a
folder, a model, or a setting, never a secret, and quote no passage text unless
the endpoint returns a requested passage to its caller.

Read endpoints use `MustExist` and do not create an index. `POST /v1/index`
starts an explicit run and may create the index outside the indexed folder.
The only state-changing operations are starting or cancelling an index run,
an ask with a session, and session or bookmark changes. The API exposes no
configuration write, mail sync, evaluation, cache maintenance, or setup caller.

### D5. Ask behavior and streaming

`POST /v1/ask` never indexes. It requires an existing index and returns 404
`no_index` otherwise, even when the folder changed since the last run.
`GET /v1/index/status` reports the last index time so a client can choose to
start a run. With `session`, the core loads the stored exchanges as history and
the last stored question as the previous question, then appends the finished
exchange as the terminal and `ask --session` do. Without `session`, the call
writes nothing to the session store.

The ask deadline is ten minutes. The design document mentions both five and
ten minutes; this change uses ten minutes consistently in the spec and error
table. A cancelled request stops retrieval or model work through its context.
Closing a streaming connection cancels the answer; no further token is sent,
and a partial answer is saved only when the request named a session, as the
terminal does.

The stream format is server-sent events. Events are `retrieved`, `token`, and
`done`, with `error` only before the first token. After a token, an error is
reported in `done` with `"outcome":"answered"`, `"partial":true`, and a note.
The non-streaming response returns the ask document plus `session` and
`session_saved`. If a session save fails after a good answer, the answer is
returned with `session_saved: false` and a warning; the answer is not
discarded.

### D6. Index run registry and cancellation

One run is active per workspace in a server process. A second `POST /v1/index`
for that workspace returns 409 `conflict`. The server owns a process-scoped
context for a run, not the request context of the request that returned 202.
`POST /v1/index/cancel` looks up the active run and cancels that context;
server shutdown or interrupt cancels active runs. Closing an index event stream
only stops that subscription and does not cancel the run.

The existing index lock in `internal/index` still protects across processes.
`GET /v1/index/status` reports the lock and index metadata when another
process is writing, or says that another process holds the lock. A run started
by another process is not in the server registry and cannot be cancelled by
this server's cancel endpoint.

Index events deliver one `progress` event per phase change or at most every
200 milliseconds, whichever comes first, with the fields of
`index.Progress`: phase (`files`, `ocr`, `embed`, `ivf`, `maintain`), done,
total, path, and the shared embedding plan when present. A final `done` event
carries the summary. The event stream ends after `done` or when the client
closes it.

### D7. Sessions, bookmarks, and store lifecycle

The core opens the conversation store lazily and keeps it for the process.
Reads use `conversation.OpenExisting`; a save opens the store when needed.
Writes are serialized by the store connection. The server caches at most one
open workspace session per workspace, keyed by folder and configuration
modification time, and closes a cached session when the configuration changes
or an index run finishes. The first version may open per request; the cache is
an internal performance choice and does not change results.

Session deletion removes exchanges and bookmarks only. The HTTP API has no
confirmation prompt; the client is responsible for asking its user, and the MCP
`session_delete` tool is marked destructive. `GET /v1/sessions/{id}/markdown`
returns `text/markdown` and writes no file. Bookmark creation toggles an
existing bookmark: it returns 201 with the bookmark when added and 200 with
`"removed": true` when removed.

### D8. Read endpoints and reused documents

`GET /v1/health`, `GET /v1/workspaces`, `GET /v1/models`,
`GET /v1/filters`, `POST /v1/search`, `POST /v1/citation`,
`GET /v1/sessions`, `GET /v1/sessions/{id}`,
`GET /v1/sessions/{id}/markdown`, `GET /v1/bookmarks`, `GET /v1/doctor`, and
`POST /v1/estimate` are read operations. `GET /v1/models` reports the
configured chat and embedding backend, model names, context window, and
whether a key is present without returning a key value and without contacting
a model service. Search calls no model and stores nothing. Citation returns
the passage and locator, or 404 when the index no longer holds it. Doctor and
estimate reuse `internal/doctor` and the existing estimate path unchanged.

The open question about a settings endpoint is resolved as out of scope for
this version: clients read models, filters, and doctor instead of the full
effective configuration. It also reports no egress recipient; a refused request
only reports that confirmation is missing and names the setup command.

### D9. Limits, errors, and concurrency

The core enforces a 64 KiB request body, a 1 to 2000 character cleaned
question, at most four concurrent asks, one index run per workspace, and a
ten-minute ask deadline. An ask beyond four active asks waits up to one second
for a slot, then returns 429 `busy` with `Retry-After: 1`. Read requests are
not subject to the ask concurrency bound. Timeouts return 504 `timeout`;
unavailable model or embedding services return 503 `model_unavailable`; a
store or index failure that is not the caller's returns 500 `internal`.

The error codes are `bad_request` (400), `unauthorized` (401),
`forbidden_egress` (403), `not_found` and `no_index` (404), `conflict` (409),
`busy` (429), `model_unavailable` (503), `timeout` (504), and `internal` (500).
A missing workspace, session, bookmark, or passage is `not_found`; a workspace
without an index is `no_index`.

### D10. MCP tool set and protocol behavior

The MCP server uses line-delimited JSON-RPC over standard input and standard
output. Standard output carries protocol messages only, and all diagnostics go
to standard error. It implements the `initialize` lifecycle, `tools/list`, and
`tools/call`, announces the name `idxr`, the build version, and the supported
protocol version, and advertises the `tools` capability only. No resources or
prompts are added in this version.

The tool set stays explicit and matches the design document: `workspaces`,
`search`, `ask`, `citation`, `index_status`, `index_start`, `index_cancel`,
`sessions`, `session_get`, `session_delete`, `bookmarks`, `bookmark_toggle`,
`doctor`, `models`, `filters`, and `estimate`. Looping tools with actions was
considered and is not chosen because explicit names make the annotations and
schemas clearer. Each tool declares an input and output JSON Schema. The answer
and search result also appear in `structuredContent`; the text content holds
the answer with numbered sources as a person would read it.

Tool annotations follow the design: read-only tools set `readOnlyHint: true`;
`ask` is not read-only; `session_delete` sets `destructiveHint: true` and
`idempotentHint: false`; `index_start` sets `idempotentHint: false`;
`openWorldHint` is false for local-only read tools, true for `ask`, true for
`index_start` when its embedding backend is remote, and true for `search` only
when its query embedding is remote. MCP has no token stream for a tool result,
so `ask` returns the final answer. `index_start` returns at once and sends
`notifications/progress` when the client supplies a progress token.

A failure a person must act on, such as an unconfirmed remote configuration, is
a tool error with `isError: true` and the setup sentence, not a JSON-RPC
protocol error. Unknown methods, invalid parameters, and unknown tool names are
JSON-RPC protocol errors. The server sends the three instruction rules from the
design: one corpus is one workspace, pass a session to continue a conversation,
and open a citation through the citation tool or editor instead of guessing a
line.

### D11. Versioning and documentation

The HTTP major version is in the path (`/v1`) and in the health document
(`"api": "1"`). Existing command document versions stay inside results. A new
response key or optional input is additive. A removed or renamed key, or a
changed output shape, needs a new HTTP path version or a new MCP tool name; a
breaking MCP change also moves the server version. The token does not expire;
rotation is manual. A Unix socket transport is noted as a possible later
addition, not part of this change.

README, command help, and filter or model help are updated with the new
commands, flags, token path and permissions, loopback restriction, stream
events, limits, and examples. The existing CLI and terminal behavior are
unchanged.

## Testing

Handler tests use `httptest`, a fake model from `internal/llm/llmtest`, a
temporary configuration, and a temporary state directory. Tests cover token
missing, wrong, correct, mode, malformed existing file, and rotation; bind and
Host refusal; egress 403 with nothing sent; stream events, cancellation, and
partial-session save; index start, progress, cancel, 409 conflict, and another
process's lock; session list, show, markdown, continue, delete, bookmark
toggle, and save failure; MCP spawn over pipes with initialize, tools/list,
tools/call, progress, and standard output purity; race tests for the registry,
cache, and store; and fuzz tests for JSON decoders and the question field.
Final checks include formatting, vet, cross-builds, the existing test suites,
race tests, and OpenSpec validation.
