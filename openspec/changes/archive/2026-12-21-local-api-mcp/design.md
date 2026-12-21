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
`document-formats` added text, HTML, DOCX, and EPUB kinds and kind-aware
locators, and the index stores `kind`, heading, line, page, and character
range fields for every passage.

The command documents use version 1. The session store and index schema already
have their own migrations, and the configuration file is at version 2. The new
work is a protocol layer over those pieces, not a second engine.

## Goals / Non-Goals

**Goals:**

- Run one shared service core and expose it through a loopback HTTP server and a
  standard input and output MCP server.
- Keep the existing safety behavior in one place: folder checks, scoped egress
  confirmation, secret redaction, no writes inside indexed folders, and no
  secrets in logs or responses.
- Keep the `/v1` contract stable and reuse existing command JSON fields and
  document versions.
- Make search, ask, and citation results carry the complete kind-aware locator
  fields, so a client can open a citation without guessing or parsing text.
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
  validation and cleaning, error codes, limits, the index run registry,
  conversation store lifecycle, and workspace resolution. It calls the existing
  packages and does not import HTTP or MCP.
- `internal/httpapi` owns the loopback listener check, token handling, bearer
  and Host checks, request body decoding, server-sent event writing, and the
  access log. It translates HTTP requests into core calls.
- `internal/mcp` owns the line-delimited JSON-RPC transport, initialize and
  capability negotiation, tool listing, input and output schemas, annotations,
  tool calls, and progress notifications. It translates tool calls into the
  same core calls.

`internal/index` gains read-only helpers: lookup of one stored passage by path
and locator fields; a public estimate helper; a sidecar file beside the index
that records the last completed run time, read and written without changing the
index schema; and a lock probe that distinguishes a write lock from an open
lock, ignores locks held by the same process, and creates no lock file.
`cmd/idxr` adds the `serve` and `mcp` subcommands and wiring. The
MCP package depends on the core, not on the HTTP package, and the core depends
on neither transport. The standard library provides `net/http`,
`encoding/json`, and server-sent event encoding, so no new module dependency
is added.

### D2. Requests, workspace selection, and the document contract

POST requests take a JSON body with an optional `workspace` string. GET and
DELETE requests take an optional `workspace` query parameter where a workspace
applies; `GET /v1/sessions` also accepts `all=true`. A `folder` field in a
body or query is refused as `bad_request`. The active workspace is the default,
and an unknown workspace returns `not_found`. Session and bookmark lookups by
id do not take a workspace; the id determines its folder. The MCP workspace
rule applies only to workspace-scoped tools; tools without a workspace input
are listed in the MCP specification.

The core rejects unknown request fields and trailing JSON values, and enforces
the 64 KiB body limit before decoding. The API reuses the `ask` question
cleaning and bounds: control characters other than newline and tab and
invisible direction marks are removed, and the cleaned question must be 1 to
2000 characters. The cleaning helper moves from `cmd/idxr/ask.go` to a shared
internal package; CLI output and status codes do not change. An invalid
question or filter is `bad_request` (400).

The health document keeps `"api": "1"`. Existing command documents keep
`"version": 1` and their existing keys. `session` already exists on the ask
document; the API adds `session_saved`. New API response keys are additive. New
API documents use UTC RFC 3339 times ending in `Z`. Embedded existing command
documents keep the time format of their command; session responses use UTC RFC
3339 like `idxr sessions`.

JSON is the default response form, with explicit exceptions: `DELETE`
endpoints return 204 with no body, `GET /v1/sessions/{id}/markdown` returns
`text/markdown`, and ask and index streams return `text/event-stream`. JSON
errors use `{"error":{"code":"...","message":"...","details":{...}}}`.

The core defines concrete documents:

- workspaces: `{"active":"name","workspaces":[{"name":"notes","folder":"/path"}]}`.
- models: `{"chat":{"backend":"local","model":"...","context_tokens":8192,"context_source":"setting|known_model|unknown","key_present":false},"embedding":{"backend":"local","model":"...","key_present":false}}`.
  A nil configured model is `null`. `context_tokens` is the configured value,
  the known remote table value, or `0` with `context_source: "unknown"`; the
  endpoint contacts no model service.
- filters: `{"filters":["folder","file","kind","heading","section","after","before"],"kinds":["markdown","md","pdf","text","txt","html","docx","epub"]}`.
- search: `{"mode":"keyword|hybrid","notice":"","filters":{...},"hits":[...],"dropped":[...]}`.
  A hit has `number`, `path`, `kind`, `heading`, `locator`, `first_line`,
  `last_line`, `page`, `char_start`, `char_end`, `text`, `score`, `in_keyword`,
  and `in_vector`; dropped entries have the same fields without `number`.
- citation: `{"path","kind","locator","heading","first_line","last_line","page","char_start","char_end","text"}`.
- ask: the existing `ask` document plus `session_saved`; its citations include
  the kind and character-range fields above.
- index start: `{"workspace":"notes","started":"<UTC>"}`.
- index cancel: `{"workspace":"notes","cancelled":true}`.
- index status: `{"workspace":"notes","last_indexed_at":"<UTC>","active":false,"phase":"","done":0,"total":0,"path":"","plan":null,"other_process":""}`.
  `other_process` is `""`, `"write"`, or `"open"`; `last_indexed_at` is `""`
  before any completed run. `plan` is null or the embedding document shape.
- index events: `progress` data has `phase`, `done`, `total`, `path`, and
  `plan` in the embedding document shape or null; `done` data is the existing
  `idxr index --json` document plus `workspace`.
- bookmarks: `{"bookmarks":[...]}`. A bookmark has `session`, `exchange` (the
  persistent exchange sequence), `citation` (0 for the answer), `at`,
  `question`, `answer`, `body`, and `source` when a citation is set. `source`
  has the stored citation fields `number`, `path`, `kind`, `locator`,
  `first_line`, `last_line`, `page`, and `heading`.
- doctor: the existing doctor document (`version`, `command`, `ok`, `checks`,
  `error`).
- estimate: the existing embedding document fields `passages`, `tokens`,
  `seconds`, `cost_usd`, `price_per_million`, and `remote`. `cost_usd` and
  `price_per_million` are zero unless the embedding backend is remote and a
  price is set.

When no configuration exists, workspaces returns an empty list and empty
active, models returns null entries, filters returns the static list, and
doctor returns a report with its failed configuration check. A workspace-scoped
operation with no active workspace and no named workspace returns `not_found`;
`sessions?all=true` lists stored sessions, and `doctor` returns a report.

### D3. Workspace access modes and egress

The core has two workspace access paths:

- A local read opens the configuration, resolves the workspace, checks the
  folder with `session.CheckFolder`, and opens the index read-only or the
  conversation store. It builds no model clients and applies no egress rule.
  Workspaces, models, filters, sessions, bookmarks, citation, index cancel,
  and estimate use this path. Citation and estimate return 409 `conflict` when
  the read-only index open reports a pending write-ahead log. Index status and
  index events do not open SQLite; they use the active run registry, index
  file existence, the sidecar last-indexed file, and lock state.
- A model session uses `internal/session.Open` with the same configuration,
  folder, and workspace selection as the commands. It builds the model clients
  and applies the egress rule. Ask, search, and index start use this path.
  Search and ask use `MustExist` so they cannot create or upgrade an index; a
  workspace without an index returns `no_index`. The core never sets
  `Confirmed` and never writes a confirmation record.

An unconfirmed configuration that sends data off the machine returns 403
`forbidden_egress` with the setup sentence on ask, search, and index start,
before any model call. For those three operations the egress check precedes a
missing-index check, matching `session.Open`. Local reads do not return 403;
a missing index on a local read returns 404 `no_index`. Doctor calls
`internal/doctor.Run` directly, works without a configuration, and reports an
unconfirmed remote endpoint as a failed check without contacting it. It never
returns 403. The refusal names the workspace and folder when useful, but not
the recipient or another secret.

### D4. Loopback listener, token, and Host checks

`serve` accepts only `127.0.0.1`, `[::1]`, or a host name whose every resolved
address is `127.0.0.1` or `::1`. It refuses `0.0.0.0`, `::`, public addresses,
other loopback addresses such as `127.0.0.2`, and any host name with another
address. The default is `127.0.0.1:0`; port 0 lets the operating system choose
a free port, and the bound address is printed to standard error. The server
prints no standard output, does not daemonize, and exits with the interrupt
status used by the other commands.

The token path defaults to `<state dir>/api.token` and may be overridden with
`--token-file`. If the file is missing, `serve` creates it with 32 random bytes
encoded as base64url without a newline, with mode 0600 in a directory created
with mode 0700. If the file exists, it must be a regular file with no group or
other permission bits; otherwise startup fails naming the path and never the
value. A resolved token path inside any configured workspace folder is refused
before creation, so no secret file is written inside an indexed folder. A
missing or wrong token returns 401 `unauthorized`; comparison is constant
time. `GET /v1/health` is the only route without a token. Rotation is manual:
stop the server, delete the file, and start it again.

Every request, including health and preflight requests, passes the Host check.
The accepted `Host` values are `127.0.0.1:<port>`, `localhost:<port>`, and
`[::1]:<port>` for the bound port. Another Host value is refused before any
handler runs. The server sends no cross-origin resource sharing headers and
does not answer a preflight request, so a browser page cannot read a response.

Both `serve` and `mcp` refuse to start when the state directory is inside a
configured workspace folder, matching the existing state-directory rule. The
checks use resolved paths.

### D5. Privacy and write boundaries

Responses never carry an API key, a mail password, a keyring value, a token, or
a session secret. The access log records method, path, status, duration,
workspace name, and byte counts only. It records no question, answer, passage,
Authorization header, token, or request body. Error messages may name a
folder, a model, or a setting, never a secret, and quote no passage text unless
the endpoint returns a requested passage to its caller.

Read endpoints use an existing index and do not create one. `POST /v1/index`
starts an explicit run and may create the index outside the indexed folder.
The only state-changing operations are starting or cancelling an index run,
an ask with a session, and session or bookmark changes. The API exposes no
configuration write, mail sync, evaluation, cache maintenance, or setup caller.
The token path check in D4 keeps startup from writing inside an indexed folder.

### D6. Search, filters, and citation lookup

Search calls no chat model. Keyword search calls no model; hybrid search calls
the configured embedding model to embed the query, which may leave the machine
and is covered by the egress rule and egress log. Search uses an existing
index and does not create or upgrade one; no index returns 404 `no_index`. The
response carries `mode`, `notice`, `filters`, numbered hits with all locator
fields, and dropped passages. Search stores nothing.

The filter endpoint reports all seven filters and the accepted kind values.
The kind values come from the shared filter parser so the endpoint and parser
cannot drift.

Citation lookup uses the stored passage fields, not a guess from a text
locator. The request supplies `path` and optional `kind`, `heading`,
`first_line`, `last_line`, `page`, `char_start`, and `char_end`. The index
lookup matches a stored passage whose path and every supplied field equal the
request. One match returns the citation document; no match returns 404
`not_found`; more than one match returns 400 `bad_request` asking for more
locator fields. A request with no path or no locator field returns 400. The
lookup reads the index only, creates nothing, and does not read or re-extract
files. It returns 409 `conflict` when the read-only open reports a pending
write-ahead log.

### D7. Ask behavior, outcomes, and streaming

`POST /v1/ask` never indexes. It requires an existing index and returns 404
`no_index` otherwise, even when the folder changed since the last run, after
the egress check. With `session`, the core loads the stored exchanges as
history and the last stored question as the previous question, then appends
the finished exchange as the terminal and `ask --session` do. A session id
from another workspace returns 400 `bad_request`. Without `session`, the call
writes nothing to the session store.

The ask deadline is ten minutes. A cancelled request stops retrieval or model
work through its context. Closing a streaming connection cancels the answer; no
further token is sent, and a partial answer is saved only when the request
named a session, as the terminal does.

Non-streaming outcomes map as follows:

- When no chat model is configured, a `no_passages` result is reported as
  `no_model`, matching the CLI.
- `answered`, `no_passages`, `no_model`, `no_room`, and `model_empty` return
  200 with the ask document and `outcome` set. `too_long` returns 200 with the
  partial answer and outcome `too_long`. An `answered` result with an error
  after text returns 200 with outcome `model_failed` and the partial answer,
  matching the CLI.
- `model_failed` before any text returns 503 `model_unavailable`.
- A filter parse error returns 400 `bad_request` with field, value, and reason.
  Another search failure returns 500 `internal`.
- The ask deadline returns 504 `timeout`. A client disconnect cancels with no
  response.

The stream format is server-sent events. `retrieved` data has the search
document fields plus `budget_dropped`: `hits` are the numbered prompt sources
after the token budget, `dropped` holds the passages the search set aside,
both near-identical copies of a better-ranked file and passages over the
section and file caps, and
`budget_dropped` holds token-budget-dropped passages. `token` data is
`{"text":"..."}`. `done` data is the ask document plus `session`,
`session_saved`, `partial`, and `note`. `error` data is the standard error
object. A successful search emits `retrieved`; completed outcomes without
tokens (`no_passages`, `no_model`, `no_room`, `model_empty`) then emit `done`.
`too_long` carries text and tokens and follows the after-token rule.
`model_failed` before any token, timeout before any token, and another failure
before any token emit `error` and close. After tokens, an error or size limit
keeps the text and emits `done` with `outcome: "answered"`, `partial: true`,
and a note. A session save failure after a good answer returns the answer with
`session_saved: false` and a warning.

### D8. Index run registry, status, and events

One run is active per workspace in a server process. A second `POST /v1/index`
for that workspace returns 409 `conflict`. The server owns a process-scoped
context for a run, not the request context of the request that returned 202.
`POST /v1/index/cancel` looks up the active run and cancels that context;
server shutdown or interrupt cancels active runs. Closing an index event stream
only stops that subscription and does not cancel the run.

The existing index lock still protects across processes. Status and events do
not open the SQLite index: they use workspace and cache resolution, index file
existence, the active run registry, a sidecar file beside the index that records
the last completed run time, and a read-only lock probe. The sidecar file is
written only after a successful run and is preserved across a destructive
rebuild; a cancelled or failed run leaves its value unchanged. It does not
change the index schema. Status returns 404 `no_index` when no index file exists
and this server has no active run. Status does not persist or require a last
summary after a restart.

The lock probe distinguishes a write lock from an open lock and excludes locks
held by this server process. An active in-process run takes precedence and
reports `active: true` with `other_process: ""`. A different process holding
the write lock reports `write`; an open lock reports `open`. `POST /v1/index/cancel`
returns `{"workspace":"...","cancelled":true}` on success.

`GET /v1/index/events` streams only when this server has an active run for the
workspace. With no active run it returns 404 `not_found`. Progress events carry
`phase`, `done`, `total`, `path`, and the shared embedding plan when present.
A progress event is sent immediately on a phase change; within a phase at most
one event is sent every 200 milliseconds. A final `done` event carries the
existing index document plus `workspace`. The stream ends after `done` or when
the client closes it. A run started by another process is not in the server
registry and cannot be cancelled here.

### D9. Sessions, bookmarks, and store lifecycle

The core keeps one conversation store per process, opened lazily. Reads use
`conversation.OpenExisting`; a save opens the store when needed. Writes are
serialized by the store connection. The core does not cache
`internal/session.Session` or `search.Engine` across requests in the first
version: each request opens what it needs and closes it. This avoids closing a
shared engine while concurrent asks use it. A save failure after a good answer
returns the answer with `session_saved: false` and a warning.

API session documents match `idxr sessions list/show --json` and add
`exchange` to each exchange record, equal to the persistent sequence used by
bookmarks. Session deletion removes exchanges and bookmarks only. The HTTP API
has no confirmation prompt; the client is responsible for asking its user, and
the MCP `session_delete` tool is marked destructive. `GET /v1/sessions/{id}/markdown`
returns `text/markdown` and writes no file.

Bookmarks use the persistent exchange sequence, not the display number.
`POST /v1/bookmarks` toggles a bookmark: 201 with the bookmark when added, 200
with `removed: true` when removed. `DELETE` returns 204 or 404. `citation` 0
means the answer bookmark. The bookmark document fields are listed in D2.

### D10. Models, doctor, and estimate

`GET /v1/models` reports configured chat and embedding backends, model names,
key presence, and the chat context window resolved without contact: the
configured setting, the known remote table value, or 0 with source `unknown`.
It never returns a key value and contacts no model service.

`GET /v1/doctor` runs the existing doctor behavior directly. It works without
a configuration and returns 200 with the doctor document, including failed and
skipped checks. A workspace query naming an unknown workspace returns 404
`not_found`. It never returns 403 for an unconfirmed remote configuration.

`POST /v1/estimate` uses a public read-only estimate helper over an existing
index. The core passes the configured embedding model and backend identity
built the same way indexing builds it, without calling `Embed`, plus the remote
flag and price. The helper mirrors indexing's model-change rule: if the recorded
model or backend differs from the configured one, it counts every chunk for
re-embedding; otherwise it counts only chunks without vectors. It looks up the
recorded rate by the passed model and backend identity. It returns the existing
embedding document fields; `cost_usd` and `price_per_million` are zero unless
the embedding backend is remote and a price is set. A keyword-only workspace
returns zero passages and tokens with remote false. A missing index returns 404
`no_index`. It does not start an index run or write state.

### D11. Limits, errors, and versioning

The core enforces a 64 KiB request body, a 1 to 2000 character cleaned
question, at most four concurrent asks, one index run per workspace, and a
ten-minute ask deadline. An ask beyond four active asks waits up to one second
for a slot, then returns 429 `busy` with `Retry-After: 1`. Read requests are
not subject to the ask concurrency bound. Timeouts return 504 `timeout`; an
unavailable chat model that prevents an answer returns 503 `model_unavailable`.
Embedding failures follow existing degraded behavior: search falls back to
keyword with a notice and indexing records the embedding error; they are not
503 errors. A store or index failure that is not the caller's returns 500
`internal`.

The error codes are `bad_request` (400), `unauthorized` (401),
`forbidden_egress` (403), `not_found` and `no_index` (404), `conflict` (409),
`busy` (429), `model_unavailable` (503), `timeout` (504), and `internal` (500).
A missing workspace, session, bookmark, or passage is `not_found`; a workspace
without an index is `no_index`; an invalid filter or ambiguous locator is
`bad_request`; an index with a pending write-ahead log is `conflict`.

The HTTP major version is in the path (`/v1`) and in the health document
(`"api": "1"`). Existing command document versions stay inside results. A new
response key or optional input is additive. A removed or renamed key, or a
changed output shape, needs a new HTTP path version or a new MCP tool name; a
breaking MCP change also moves the server version. The token does not expire;
rotation is manual. A Unix socket transport is noted as a possible later
addition, not part of this change.

### D12. MCP tool set and protocol behavior

The MCP server uses line-delimited JSON-RPC over standard input and standard
output. Standard output carries protocol messages only, and all diagnostics go
to standard error. It implements the `initialize` lifecycle, `tools/list`, and
`tools/call`, announces the name `idxr`, the build version, and the supported
protocol version, and advertises the `tools` capability only. No resources or
prompts are added in this version.

The tool set stays explicit and matches the design document: `workspaces`,
`search`, `ask`, `citation`, `index_status`, `index_start`, `index_cancel`,
`sessions`, `session_get`, `session_delete`, `bookmarks`, `bookmark_toggle`,
`doctor`, `models`, `filters`, and `estimate`. Each tool declares an input and
output JSON Schema. The answer and search result also appear in
`structuredContent`; the text content holds the answer with numbered sources as
a person would read it.

Workspace-scoped tools accept optional `workspace`: `search`, `ask`,
`citation`, `index_status`, `index_start`, `index_cancel`, `sessions`,
`bookmarks`, `doctor`, and `estimate`. `workspaces`, `models`, `filters`,
`session_get`, `session_delete`, and `bookmark_toggle` take no workspace input.

Tool annotations follow the design: read-only tools set `readOnlyHint: true`;
`ask` is not read-only; `session_delete` sets `destructiveHint: true` and
`idempotentHint: false`; `index_start` sets `idempotentHint: false`;
`openWorldHint` is false for local-only read tools, true for `ask`, true for
`index_start` when its embedding backend is remote, true for `search` only
when its query embedding is remote, and true for `doctor` because doctor may
contact a configured remote endpoint for its model list.

MCP has no token stream for a tool result, so `ask` returns the final answer.
`index_start` returns at once and sends `notifications/progress` when the client
supplies a progress token. Progress maps `index.Progress` to MCP fields:
`progress` is `done`, `total` is `total`, and `message` is compact JSON with
`phase`, `path`, and `plan` when present. At normal completion the final
notification reports phase `done` and `cancelled: false`; when a run is
cancelled it reports phase `done` and `cancelled: true` with the last counts,
then stops. `index_cancel` returns a tool error when no run is active. A
failure a person must act on, such as an unconfirmed remote configuration, is a
tool error with `isError: true` and the setup sentence, not a JSON-RPC protocol
error. Invalid arguments inside a known tool return a tool result with
`isError: true`; malformed JSON-RPC requests, invalid JSON-RPC parameters,
unknown methods, and unknown tool names are JSON-RPC protocol errors. The server
sends the three instruction rules from the design: one corpus is one workspace,
pass a session to continue a conversation, and open a citation through the
citation tool or editor instead of guessing a line.

### D13. Documentation and compatibility

README, command help, and filter or model help are updated with the new
commands, flags, token path and permissions, loopback restriction, scoped egress
rule, response documents, stream events, limits, errors, and examples. The
existing CLI and terminal behavior are unchanged. The new commands are defined
by the two new capabilities; the `headless-commands` entry-point list is left
unchanged because it describes the one-shot commands.

## Testing

Handler tests use `httptest`, a fake model from `internal/llm/llmtest`, a
temporary configuration, and a temporary state directory. Tests cover token
missing, wrong, correct, mode, malformed or empty existing file, token path
inside a workspace folder, and rotation; bind and Host refusal including other
loopback addresses; scoped egress refusal with nothing sent; local reads without
egress; doctor without configuration and with failed checks; ask outcome and
status mapping including partial and normalized outcomes; stream events,
budget drops, cancellation, and partial-session save; index start, status
without SQLite, progress rate, cancel response, 409 conflict, sidecar
last-indexed time across failure and rebuild, and another process's lock
without reporting this process's own locks; citation lookup, ambiguous/missing
locators, and pending-log conflict; search not creating an index and degrading
to keyword on embedding failure; estimate changed-model
counts and recorded rates; session list, show, markdown, continue, delete,
bookmark toggle, and save failure; MCP spawn over pipes with initialize,
tools/list, tools/call, progress completion and cancellation, shutdown
cancellation, and standard output purity; race tests for the registry and
store; and fuzz tests for JSON decoders and the question field. Final checks
include formatting, vet, cross-builds, the existing test suites, race tests,
and OpenSpec validation.

## Decisions recorded during apply

These are the choices the specification left open, made while the change was
built. Each is covered by a test.

### A1. Starting a conversation: `"session": "new"`

The specification lets an ask continue a stored session and requires that an
ask with a session opens the store when none exists, but names no way to
create a session. Without one, a client could only continue conversations the
terminal chat started, and the save-opens-the-store scenario could not occur.
`session` therefore takes the reserved value `"new"`: the exchange is saved as
the first of a new session, and the response carries its id. An id that is not
in the store is `not_found`; a value that is not an id and not `"new"` is
`not_found`; an empty value is `bad_request`. The MCP `ask` tool takes the
same value.

### A2. Statuses for what the error table does not name

- A request whose `Host` is not this server's is refused with 400
  `bad_request`, before the token is looked at, so the answer does not say
  whether a token was right.
- An `OPTIONS` request is 405 with code `bad_request`, an `Allow` header, and
  no cross-origin header. A path that exists with another method is the same.
- A path that is not part of the API, and a path that is not written in its
  clean form, is 404 `not_found`. Nothing is redirected.
- A caller that went away is sent nothing. The access log records it with
  status 499.

### A3. Request rules beyond the body

- An empty body is an object without keys, so `POST /v1/index` needs none.
- A query parameter a path does not take is refused as `bad_request`, and so
  is one given twice. `all` is `true` or `false`.
- A body on a `GET` or a `DELETE` is refused.
- `folder` is refused by name, in whatever letter case, before any other
  field is looked at, so the refusal says why.
- A request body is given 30 seconds to arrive, and one write of a response
  30 seconds to be taken. A streamed answer whose caller stops reading is
  stopped, as one whose caller went away is.

### A4. Workspace selection

- The workspace list carries `default`, the workspace a request that names
  none uses, beside `active`, the configuration's.
- `IDXR_WORKSPACE` is read once, at start, as the default of `--workspace`.
  `IDXR_FOLDER` is never read by either server. The other `IDXR_` settings
  are laid over the configuration as for the commands.
- A workspace whose folder does not exist is `not_found`. A workspace whose
  folder holds one of idxr's own directories is `conflict`.
- `serve --workspace` and `mcp --workspace` with a name the configuration
  does not hold refuse to start, status 1. With no configuration yet they
  start: the workspace list is then empty. A configuration file that exists
  but cannot be read refuses to start, status 1, so the state-directory and
  token-path checks are never skipped.
- A `--listen` value that is refused is a usage error, status 2, before
  anything is created.

### A5. The last-indexed record and the lock probe

- The record is the file `last-indexed` in the index's directory. Every run
  that completes writes it, whichever front end started it, so the status of
  a server is right after an `idxr index` in another terminal. It is written
  to a temporary file and renamed. A write that fails changes nothing about
  the run and is not reported.
- An advisory lock belongs to an open file, not to a process, so the system
  cannot say whether a held lock is this process's. `internal/index` keeps a
  registry of the lock files this process holds, and the probe asks it before
  and after it tests a lock.
- An index written by a newer build is `conflict`; one of an older schema is
  `no_index`, as `session.Open` reports it; one whose index file exists and
  was never filled is `no_index`.

### A6. Ask details

- A question waits for one of the four places after its question, its
  filters, and its session id were checked, and before anything is opened.
- Not streamed, a deadline that passes is 504 `timeout` even when text had
  arrived; the partial exchange is stored when a session was named. Streamed,
  after tokens it is `done` with `partial: true`, as any other late failure.
- An exchange is stored whatever the question ended as, including a model
  failure and a cancelled answer, as `ask --session` does.
- A search has a deadline of two minutes, and is 504 `timeout` past it.

### A7. Documents

- The response documents are types of `internal/api`. The commands keep their
  own types; a test compares the key sets, and another compares the document
  of `idxr ask --json` and of `idxr index --json` with the API's, value for
  value. The sentences both write are functions of `internal/api`, which the
  commands call.
- `POST /v1/bookmarks` returns the bookmark document itself with 201, and
  `{"removed": true}` with 200. The MCP `bookmark_toggle` tool returns
  `added`, `removed`, and `bookmark`.
- `GET /v1/sessions/{id}/markdown` writes times as `idxr sessions export`
  does, so the two forms of one conversation are the same text.
- The estimate counts the passages the index holds. A file the next run
  would read for the first time is not known yet.

### A8. MCP protocol

- The server implements protocol version `2025-06-18`, and agrees to
  `2025-03-26` and `2024-11-05` when a client asks for one of them.
- It answers `ping`, and acts on `notifications/cancelled`: the call is
  stopped and not answered.
- Tool calls run beside the reader, at most sixteen at once, so a status or
  a cancel is not kept waiting by a long answer. A call whose id is that of a
  call still running is refused as an invalid request.
- A message longer than 1 MiB is refused and the session goes on. A batch is
  an invalid request.
- `openWorldHint` of `search` and `index_start` is read from the
  configuration when the tools are listed.

### A9. The token

The token file holds a non-empty UTF-8 token of at most 4096 bytes without
white space or control characters. A file a person wrote by hand with a short
token is therefore accepted: the file is theirs and private. The token the
server makes is always 32 random bytes.

### A10. Found in review, and changed

An independent review of the built change found no way past the token, the
Host check, the egress rule, or the folder rule, and six defects, each fixed
and covered by a test:

- A request refused without its body being read held its connection until
  the rest of the body came, which could be never, with no token needed. A
  body now has 30 seconds from the moment the request arrives, and two
  seconds more once the request was answered without reading it.
- A request the server ended because it was stopping was treated as a caller
  that went away, and was sent nothing. It is now 500 `internal`, saying that
  the server is stopping; only a caller that really went away gets no answer.
- A start that was still opening the index was visible as a run. It now only
  holds the workspace's place until its session is open: a status, a
  subscriber, and a cancel do not see it.
- A question with `"session": "new"` that ended in an error left a session
  the caller was never told about. An error after a save now carries
  `session` and `session_saved` in its details.
- An MCP client that wrote its requests and closed the pipe got no answer to
  the calls still running. The end of the input now lets them finish; an
  interrupt stops them.
- With an index file that was created and never filled, ask and search
  reported `no_index` before the egress refusal. The refusal now comes first
  there too.

### A11. Found in the second review, and changed

- The egress pre-check treats an index as filled only when its folder is
  recorded, so a SQLite-created but unfilled index also refuses first.
- The service marks itself stopping before request contexts are ended, so an
  in-flight request during shutdown receives 500 `internal` instead of an
  empty 200; a real caller disconnect still receives no response.
- A cancellation during maintenance marks the run cancelled and leaves the
  previous last-indexed time unchanged.
- An index written by a newer build returns 409 `conflict` for ask and search,
  as it already did for citation, estimate, and index start.
- An MCP notification is never answered, even when its JSON-RPC version or
  method is invalid.
- Tracked lock acquisition registers under the same lock that `ProbeLocks`
  holds, so a transient lock of this process cannot be reported as another
  process's.
- A configuration that exists but cannot be read now refuses startup, and
  `StateDirProblem` returns the configuration error instead of treating it as
  no workspace, so the state-directory and token-path safety checks cannot be
  skipped.

### A12. Found in the third review, and changed

- Ask and search open an existing index read-only when `MustExist` is set.
  A non-empty SQLite database with no idxr tables is refused as `no_index`
  instead of having the idxr schema written into it. When a write-ahead log is
  pending, the writing open is still used so a reader sees the index as it is.
  `index.Open` also no longer creates the schema in a non-empty database with
  no tables.
