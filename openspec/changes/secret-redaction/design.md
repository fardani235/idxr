# Design

## Context

See `proposal.md` for the motivation and
`specs/secret-redaction/spec.md` for the required behavior.

The answer and re-ranking paths are shared by the terminal chat and `ask`:

- `internal/ask.Service.Answer` searches, optionally re-ranks the candidate
  passages through the chat model, expands sections, calls
  `llm.BuildPrompt`, and streams the answer.
- `llm.BuildPrompt` builds the numbered source blocks, applies `guardSource`,
  counts the prompt, and drops whole sources that do not fit. `llm.RerankMessages`
  clips each passage to `RerankPassageChars` and clips the heading the same way
  before building the re-ranking request.
- `internal/session.Apply` rebuilds the chat client, embedder, and egress
  recorders on every configuration change and knows whether the chat endpoint
  is remote and whether it is on this machine (`Remote.OnThisMachine`).
- The terminal chat shows notes on an exchange; `stop()` settles a stopped
  exchange through `ask.Interrupted(...)`, not through the final `ask.Outcome`.
  `ask` reports warnings in text on standard error and in the `warnings` array
  of its JSON document.
- `internal/config` holds optional file-only sections such as `tui` that are
  normalized, checked, and preserved by `config set`.

## Goals / Non-Goals

**Goals:**

- Remove detected secret values from passage text and headings in every
  outbound prompt to a remote chat model, including the re-ranking call.
- Keep the index, local citation text, in-memory exchange hits, and stored
  citation records unchanged. The conversation store keeps citation places and
  answer text, not passage text.
- Make redaction visible to the model through the placeholder and prompt rule,
  and visible to the reader through a chat note and an `ask` warning, including
  for stopped, failed, cut-off, and no-room outcomes.
- Give the user a per-config allowlist of regular expressions for values they
  know are safe.
- Make prompt fitting, token counts, and the egress log describe the redacted
  request that was sent.
- Do nothing to local chat models, loopback remote endpoints, questions,
  earlier turns, and remote embedding batches.

**Non-Goals:**

- No redaction of questions, earlier conversation turns, or answers already
  stored in a session.
- No redaction of remote embedding batches. This change covers passages offered
  to the chat model, including the re-ranking call.
- No new secret detector plugin, configuration environment variable, command
  prompt, or allowlist editor in the setup screen.
- No change to the index schema, configuration version, stored session shape,
  or local display of citations.
- No promise of complete data-loss-prevention detection. The detector covers
  common shapes and high-entropy values; false positives and misses remain
  possible and visible.

## Decisions

### D1. When, what, and how re-ranking is scanned

The redactor is active only when the configuration selects the remote chat
backend and its URL is not on this machine. This is the same boundary the
egress log uses for chat and re-ranking. A local chat model and a remote
endpoint with a loopback address do not scan or report redaction.

For an answer prompt, `ask.Service` copies each offered `llm.Source` after
section expansion and before `llm.BuildPrompt`, redacting its `Text` and
`Heading`. Paths and locators are not altered so citations and the prompt's
source labels keep their identities.

For re-ranking, the whole passage text and heading are redacted first, before
clipping to `RerankPassageChars`. Clipping the redacted copy does not split a
`[redacted]` marker: when the next rune falls inside a marker, the marker is
kept whole, which may add a few runes at the clip edge. A secret that begins
before the clipping boundary and ends after it is therefore replaced as a whole
and no prefix of it reaches the prompt. The count includes only replacements
whose original span starts before the clipping boundary.

The scan is per request. A value can be replaced in the re-ranking request and
again in the answer prompt when both calls are sent; the count is the number of
values replaced in the text actually sent. The message wording calls these
values, not distinct passages, so the count is accurate in both cases.

### D2. A separate redaction package

A new `internal/redact` package owns detection, allowlist matching, and the
placeholder. `Redact(text) (out string, replaced int)` is pure and has no
session or terminal dependency. A `Redactor` is built from the allowlist
patterns. The package has no new dependency and uses Go's regular expression
engine, so patterns are linear-time RE2 expressions.

The scanner combines:

- Known credential shapes: PEM private-key blocks, JSON Web Tokens, AWS access
  key IDs, GitHub tokens, Slack tokens, Google API keys, Stripe live/restricted
  keys, common `sk-` API keys, and `Authorization: Bearer` or `Basic` values.
- A high-entropy rule for contiguous runs of ASCII letters, digits, or
  standard or URL-safe base64/hex punctuation (`+`, `/`, `=`, `_`, `-`) of at
  least 32 bytes that contain at least one letter and one digit and have a
  character entropy of at least 3.0 bits per byte. The 32-byte length and
  3.0-bit threshold keep random 32-character hexadecimal and base64 values,
  while leaving ordinary prose, short identifiers, and low-entropy runs alone.

Candidate spans are defined per detector family:

- A PEM private-key candidate is the whole block from its BEGIN line through
  its END line.
- A JSON Web Token or prefixed API token is the complete token including its
  prefix (`sk-`, `ghp_`, `AKIA`, and so on).
- An `Authorization: Bearer` or `Basic` candidate is the credential value after
  the scheme, not the header name or scheme.
- A high-entropy candidate is the complete run.

Candidates from all rules are reduced to non-overlapping spans, preferring the
earliest start and then the longest span. Each selected span is checked against
the allowlist after overlap reduction. Each allowlist entry is compiled as a
whole-candidate expression (`\A(?:entry)\z` style) so matching is not affected
by Go's leftmost-first alternative order; a partial match does not exempt a
candidate. An allowed span is left unchanged and not counted. Every other span
is replaced with `[redacted]`, and the count is the number of spans replaced.
The scanner never returns or logs the matched value, and an invalid allowlist
error never quotes the rejected pattern.

### D3. Telling the model

The prompt builders carry a fixed rule in `llm.SystemPrompt` and
`llm.RerankPrompt`: text written as `[redacted]` was removed before the prompt
reached the model, and the model must not guess or restore it. The placeholder
and instruction are present in every prompt, including local prompts; only
remote prompts can contain redacted source blocks. This avoids changing the
prompt shape per request and keeps prompt counting deterministic. Tests for the
local no-scan rule inspect the source blocks and the absence of a redaction
notice, not the whole prompt for the literal `[redacted]`; remote tests inspect
source blocks for the expected marker count and the absence of the original
secret, separate from the fixed instruction. The system and re-ranking prompts
are part of the token count.

### D4. Redactor lifecycle in the session

`Session.Apply` rebuilds the redactor on every call from the effective `cfg`
and the same `remote != nil && !remote.OnThisMachine()` check used for the chat
client and egress recorders. It sets the redactor to nil at the start alongside
the other rebuilt clients, before any early return or error, and then installs
a redactor only when `cfg.Chat.Backend == config.ChatRemote` and the remote
endpoint is off this machine. It does not depend on the egress log existing or
on a usable state directory. Switching from local to remote in the setup
screen, which calls `Apply`, therefore enables redaction, and switching back
disables it.

`Session` exposes the redactor for `ask.Options`. A redactor builds and
compiles the allowlist once per `Apply`; invalid patterns are already refused
by configuration validation, and a compile failure is returned as an error
rather than silently disabling redaction.

### D5. Reporting the count and telling the reader

`ask.Options` gains an optional redactor interface. The service accumulates the
count of values replaced in requests actually sent: re-ranking contributes only
when the call is sent after the fit check, and the answer contributes the
counts of the first `len(prompt.Sources)` offered sources, since later ones
were dropped by the budget and never sent.

The final count for a question is carried on both `ask.Event` for `Retrieved`
and on `ask.Outcome`. `Retrieved` is emitted after both the optional re-ranking
call and the answer prompt fit and before streaming, so the count is final
there. The terminal chat records the count and appends the warning note in
`onRetrieved`; a later stop through `ask.Interrupted` keeps the note already
attached to the exchange. `ask` emits the warning in its `Retrieved` callback,
before any stream or outcome failure path can return. Failure outcomes after a
sent redacted prompt or re-ranking call (`ModelFailed`, `TooLong`, `Stopped`,
`NoRoom`) therefore include the warning in text and in the JSON `warnings`
list; early failures and local or loopback questions have a zero count and no
warning. The Outcome field remains set for callers and tests.

A shared sentence builder in `internal/session` (beside the re-ranking note
builder) turns the count into these exact sentences:

- One: `Secret text was redacted before sending to the model: 1 value replaced
  with [redacted]. Add a safe pattern to redaction.allow to keep it.`
- More: `Secret text was redacted before sending to the model: N values
  replaced with [redacted]. Add a safe pattern to redaction.allow to keep it.`

It never includes a value, path, or locator. The sentence is on standard error
and in the JSON `warnings` array for `ask`; with `--quiet` it remains, as
warnings do. No count means no sentence.

### D6. The allowlist setting

Add an optional `Redaction *Redaction` section to `config.Config` with
`json:"redaction,omitempty"` and `Allow []string` mapped to `json:"allow"`.
Absent or null means no patterns. An empty section or empty list is valid and
means no patterns. Non-object `redaction`, non-list `allow`, and non-string
entries are refused with a message naming `redaction.allow`; the section
unmarshals with a custom decoder so the key is named rather than relying on
the raw JSON type error. It follows the optional file-only pattern of `tui`: it
is edited in the file only, and `config set` starts from the existing file and
keeps it.

`Normalize` validates at most 100 entries, each entry a non-empty string of at
most 256 bytes and a valid Go regular expression; errors name
`redaction.allow` and quote no pattern. Empty lists normalize to an empty list
so saved JSON holds `[]` rather than `null`. The `config` text adds a
`redaction` row: `allow none (default)` when the effective list is empty,
`allow 1 pattern` for one, and `allow N patterns` for more. The configuration
JSON document carries the `redaction` object with its `allow` list when the
file sets a non-null section, and omits it when the section is absent or null.
`config set` has no flag for it and preserves it.

An invalid allowlist file fails in `config.Load`, like any other invalid
setting: `idxr config` exits 1 with an error naming `redaction.allow`; in JSON
mode the document sets `error`, has `config` null, and has an empty `problems`
list.

### D7. Fitting, counting, and logging

Redaction happens before prompt fitting and before the egress recorder is
called. For an answer, the redacted copies are passed to `llm.BuildPrompt`, so
the token cost, the whole-source fit decision, and the egress line's token
count all describe the redacted request. For re-ranking, the whole passage is
redacted and clipped first, then placed in `llm.RerankPassage` before
`llm.RerankMessages` and `llm.RerankFits`/`llm.RerankTokens`, so the same holds
for that call. Redaction can shorten a passage enough for it to fit; the fit
uses the redacted copy, and the source remains whole.

No index, index metadata, conversation store, or citation text is changed. The
local exchange still holds the original hit and citation text; only the prompt
message copies passed to the model are redacted. The conversation store's
existing record of citation places and answer text is unchanged.

## Risks / Trade-offs

- **False positives can hide useful text** → redaction is always visible to the
  reader with the count, the placeholder is explicit to the model, and the
  allowlist keeps known-safe patterns.
- **Detection can miss unusual secrets** → the feature covers common key shapes
  and high-entropy values, not every possible secret; the README states the
  boundary instead of promising complete redaction.
- **Questions and history are not scanned** → the backlog scope is passages
  offered to the model; this limitation is documented and can be extended in a
  later change.
- **Remote embeddings still send note text** → this change covers chat and
  re-ranking prompts only; remote embedding is a separate path with its own
  index semantics and is left unchanged for now.
- **The token count can change** → the placeholder and prompt rule change the
  fixed system prompt; the token budget, prompt tests, recorded golden screens,
  and README prompt-cost examples are updated to the new prompt text.
- **Regex allowlist validation** → allowlist entries are compiled with Go's
  linear-time regular expressions and bounded in count and length, so a bad or
  expensive pattern is refused or bounded at config validation.

## Migration Plan

None. The `redaction` section is optional, absent files keep their behavior,
the configuration version does not change, and no index or session data is
migrated. Rolling back removes the scan and the optional section; the existing
index and conversations remain usable.
