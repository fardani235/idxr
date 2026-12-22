# Design

## Context

See `proposal.md` for motivation. The index already stores each passage's
path, section metadata, locator fields, text, and quantized embedding vector.
`internal/index` can locate one stored passage by locator and exposes
filtered keyword and vector scans. `internal/search` resolves the relevance
floor for an embedding model and the selected workspace's `search.min_cosine`.
The HTTP API and MCP server already share `internal/api.Service`; local reads
open the index read-only through `api.Service.openIndex` and do not apply the
egress rule. The CLI has read-only index commands such as `contents` and a
`sourceRoot` resolver; `sourceRoot` applies `IDXR_FOLDER`, which suppresses
workspace overrides, so the related command needs a workspace-only resolver.
The terminal already has asynchronous list screens and a source view.

## Goals / Non-Goals

**Goals:**

- Add one related operation with deterministic exclusion and ordering rules.
- Make it a local read: no model, no embedding backend, no egress rule, no
  writes, no index run.
- Expose the operation with one document contract through the command, HTTP
  API, and MCP tool, and a terminal screen that opens related passages.
- Reuse existing locator lookup, tokenizer, relevance floor, workspace
  selection, and index failure mapping.

**Non-Goals:**

- Add an approximate vector index path for related notes, a new embedding
  model call, or a new configuration setting.
- Change existing search, ask, citation, contents, session, or egress behavior.
- Add duplicate-copy suppression, pagination, or more than 6 related notes.
- Add related notes to saved conversations, bookmarks, or exports.
- Change the index schema or configuration file version.

## Decisions

### Implement related lookup over stored data in `internal/search` and `internal/index`

Add the related operation in `internal/search` so it can reuse the existing
BM25 keyword search, `BuildMatch`, the recorded tokenizer, `vec` scoring, and
`search.EffectiveFloor`. It takes an `index.Store`, a located source passage,
and the effective `search.min_cosine`; it does not take an `Embedder` or chat
client.

The operation locates the source passage with the existing `Store.Passage`
exact-locator lookup. It never searches the source passage's own file: the
file exclusion is applied before candidate limiting and scoring. Add an
excluded-file condition to the filtered scan path (or an equivalent store
helper) so the source file's passages cannot consume candidate slots. For
meaning-based ranking it scans stored vectors exactly, as filtered meaning
search already does; the approximate inverse-file index cannot apply an
exclusion without risking a list filled only by the cited file. The scan keeps
the best candidate per file over at most 60 candidates, orders them by score
descending and then by the smaller chunk id, and keeps at most 6 files. If the
60 candidates belong to fewer than 6 files, fewer related files are returned;
the spec states this bound explicitly.

The related lookup does not reuse the answer caps or diversity ordering: its
product is a short list of related files, so one passage per file is the only
cap needed. Near-duplicate copies remain separate files in this first version.

### Choose meaning ranking first, then keyword fallback

Meaning ranking is available when the index records a non-empty embedding
model with positive dimensions and stored vectors, and the cited passage has
a stored vector of the recorded size. Do not call `search.vectorState`: it
returns unusable when the configured embedder is absent or differs from the
index, while this operation uses only stored vectors and must not require a
configured backend. Read `Store.Embedding()` directly, load the source vector
with `Store.VectorsByID`, dequantize it with `vec.Dequantize`, and use it as
the query against the stored vectors. No query embedding is requested. The
automatic floor follows the recorded embedding model; a nonzero effective
workspace `search.min_cosine` overrides it, using `search.EffectiveFloor`.
The currently configured embedding backend or model does not change this path
because nothing is embedded; the vectors in the index are the authority. If
the index holds vectors for fewer chunks than it has, the ranking runs on the
available vectors and returns a notice naming the incomplete coverage.

Keyword fallback runs when there are no usable stored embeddings, the source
passage has no stored vector, or the vector data cannot be used. It builds an
FTS match from the source passage's text for the tokenizer recorded in the
index and runs the filtered keyword search excluding the source file. Mode is
`keyword` and the notice explains why meaning ranking was not used. If
`BuildMatch` yields no searchable keyword, the result is an empty list with a
notice. Both paths keep the same file exclusion, one-passage-per-file rule, and
6-file limit.

### Use one related document and one service method

Define the related document and passage entries in `internal/api` and return
the same success keys from the HTTP endpoint, MCP tool, and
`idxr related --json`. `source` is the located passage; `related` is a
numbered list in rank order; each related entry carries the exact
`PassageDocument` fields plus `number` and no `score`, `in_keyword`, or
`in_vector` key. Failed HTTP and MCP calls use the existing API error
envelope or tool error; only the command's `--json` failure writes a failure
document with `ok` false, `mode` empty, `source` null, `related` `[]`, and
`error` set.

Add `Service.Related` next to `Service.Citation` and `Service.Search`. It
validates the locator with the existing `CitationRequest.locator` rules,
resolves the effective workspace target with `Service.target`, opens the
existing index read-only with `Service.openIndex`, and calls the shared
related lookup with the workspace's effective `search.min_cosine`. It checks
for a changed index as `Contents` does, maps index failures through the
existing read-failure helpers, and applies no egress rule. `openIndex` already
covers missing, unfilled, older, newer, pending-write-ahead-log, and unreadable
indexes; `target` returns a conflict when the workspace folder contains idxr's
own state, cache, or configuration directory; `Store.Passage` covers no match
and ambiguity.

### Add one HTTP endpoint and one MCP tool

Register `POST /v1/related` on the existing loopback API, decoding
`api.CitationRequest` fields so the locator validation and field names match
`POST /v1/citation`. The route uses the existing no-query, JSON-body, bearer,
Host, and access-log handling. Its access log carries the workspace name and
no passage or text. A missing or ambiguous locator is 400 `bad_request`; no
passage or workspace and missing, unfilled, or older index are 404; a workspace
folder containing idxr's own directories, a pending write-ahead log, a newer
index, or an index changed during the read is 409; other read failures are
500; request cancellation uses the existing errors.

Add the `related` tool to the MCP catalog after `citation`, with the same
locator inputs as `citation`, a `related` output schema, `readOnlyHint` and
`idempotentHint` true, and `openWorldHint` false. Its `structuredContent` is
the related document and its readable text lists each related path with
locator and section, or says none were found. The explicit tool set grows from
seventeen to eighteen; existing tool names, inputs, and outputs stay additive.

### Add the `idxr related` command

Add `related` to command dispatch and help. Resolve the workspace for the run
with a workspace-only resolver that applies effective settings: do not call
`sourceRoot` unchanged because its `config.Apply` reads `IDXR_FOLDER` and
skips workspace overrides when that variable is set. The wrapper or helper
SHALL return an empty value for `IDXR_FOLDER` so the selected workspace's
folder and effective `search.min_cosine` floor are used, while `--workspace`
and `IDXR_WORKSPACE` still select the workspace and `--folder` is refused.
Open the index read-only with the same rules as `contents`, locate the
passage, call the shared related lookup, and format the shared document. The
text form prints one row per related note with `path`, `locator`, and the
section heading when present, and writes notices and the no-related sentence
to standard error only in text mode. A valid lookup with no related notes
exits 0. The command's `--json` failures use the command failure document;
invalid, missing, or ambiguous locator arguments are usage status 2;
workspace, passage, and index failures are status 1.

### Add the terminal related screen

Add a related screen and a key handler for `R`. In transcript focus, `R` acts
on the selected citation when one exists; in the source view, `R` acts on the
shown citation unless the view was opened from the contents screen or from a
related row (neither is a transcript citation). Citations of stored
conversations have a locator without passage text. The lookup resolves them
when that locator is unique. A stored PDF or EPUB citation can omit the
character range, so several passages on one page or chapter can match; the
lookup then returns the ambiguity error and asks for a more precise locator
instead of guessing. The screen runs the lookup in a goroutine with a
cancellable generation counter, like the contents screen, reads only the open
store, and writes nothing.

The related screen displays the cited source, mode, notice when present, and
up to 6 related rows with path and section/locator. It handles selection,
paging with the page keys, a scrollbar, the mouse wheel, an empty state,
loading, errors, and cancellation. `esc` while loading cancels the lookup and
returns to the opening screen, and a late result is ignored. `enter` opens the
selected related passage in the source view with a back path to the related
list; `esc` returns to the list, and from the list returns to the transcript
or source view that opened it, preserving the previous selection. The source
view opened from a related row has no citation number and no citation-only
actions: editing and scrolling remain, copy and `R` do nothing, and `esc`
returns to the related list. Track the related origin separately from the
contents and stored-conversation origins. `R` in a source view opened from
the contents screen does nothing. Update the transcript and source hints with
`R related` when the row has room.

### Reuse the existing index failures and workspace rules

The related operation does not open `session.Open`, so it opens no model and
does not apply the egress rule. It uses effective workspace settings only for
the floor and workspace selection; `search.min_cosine` workspace overrides
therefore apply naturally. There is no new index field and no new
configuration key.

## Risks / Trade-offs

- **A related lookup may read every stored vector.** The exact stored-vector
  scan is chosen to honor file exclusion and avoid backend calls; on a very
  large corpus it is slower than the approximate index. The exact path matches
  filtered search behavior; future approximate-index work can add an
  exclusion-aware path and measure it.
- **The 60-candidate bound can yield fewer than 6 files** when a few files
  dominate the ranking. The result contract is "up to 6", so this is safe; the
  bound can be revisited with measurements.
- **The relevance floor was calibrated for questions against passages, not
  passage against passage.** It may omit a related note or admit a weak one.
  The floor remains configurable through the existing global or workspace
  `search.min_cosine` setting.
- **Copies of the cited file can appear as separate related files.** File
  exclusion removes only the cited path; duplicate suppression is not part of
  this scope. The terminal labels the source and path so the reader can see the
  origin.
- **Keyword fallback is lexical.** When no stored vector exists, related notes
  may be weaker than meaning-based results; the mode and notice make the
  fallback visible.
- **Adding a tool changes the tool count.** Existing MCP clients keep their
  tool names and schemas; the explicit versioned tool set and documentation
  move to eighteen tools.
- **The source view opened from related must return to the list.** Track a
  related origin separately from the contents and stored-conversation origins
  so `esc` goes to the right screen and the view does not expose citation-only
  actions for a related entry.

## Migration Plan

No configuration, index schema, or stored-data migration is needed. Existing
indexes can answer related notes from their stored vectors and section
metadata; keyword-only and older-compatible indexes use keyword fallback.
Rollback reverts the command, endpoint, tool, and screen; existing data is
unchanged. Adding `related` to command dispatch means a folder whose first
argument is literally `related` is opened as `./related`, following the
existing command-name exception rule.

## Open Questions

None.
