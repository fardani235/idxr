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
- `internal/session.Apply` already knows whether the chat endpoint is remote
  and whether it is on this machine (`Remote.OnThisMachine`). The same check
  decides whether the egress log records chat and re-ranking requests.
- The terminal chat shows notes on an exchange, and `ask` reports warnings in
  text on standard error and in the `warnings` array of its JSON document.
- `internal/config` holds optional file-only sections (`chunking`, `tui`) that
  are normalized, checked, shown by `config`, and preserved by `config set`.

## Goals / Non-Goals

**Goals:**

- Remove detected secret values from passage text and headings in every
  outbound prompt to a remote chat model, including the re-ranking call.
- Keep the original passages in the index, local citations, and stored
  conversations.
- Make redaction visible to the model through the placeholder and prompt rule,
  and visible to the reader through a chat note and an `ask` warning.
- Give the user a per-config allowlist of regular expressions for values they
  know are safe.
- Make prompt fitting, token counts, and the egress log describe the redacted
  request that was sent.
- Do nothing on a local chat backend or a loopback remote endpoint.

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

### D1. When and what to scan

The redactor is active only when the configuration selects the remote chat
backend and its URL is not on this machine. This is the same boundary the
egress log uses for chat and re-ranking. A local chat model and a remote
endpoint with a loopback address do not scan or report redaction.

For an answer prompt, `ask.Service` copies each offered `llm.Source` after
section expansion and before `llm.BuildPrompt`, redacting its `Text` and
`Heading`. Paths and locators are not altered so citations and the prompt's
source labels keep their identities. For re-ranking, it redacts the clipped
passage text and heading that the re-ranking request will contain before
building `llm.RerankPassage`; the clipping uses the same `RerankPassageChars`
rule as `RerankMessages`, so a value outside the sent prefix is not counted as
redacted.

The scan is per request. A value can be replaced in the re-ranking request and
again in the answer prompt when both calls are sent; the count is the number of
values replaced in the text actually sent. The message wording calls these
values, not distinct passages, so the count is accurate in both cases.

### D2. A separate redaction package

A new `internal/redact` package owns detection, allowlist matching, and the
placeholder. `Redact(text) (out string, replaced int)` is pure and has no
session or terminal dependency. A `Redactor` is built once per session from the
allowlist patterns. The package has no new dependency and uses Go's regular
expression engine, so patterns are linear-time RE2 expressions.

The scanner combines:

- Known credential shapes: PEM private-key blocks, JSON Web Tokens, AWS access
  key IDs, GitHub tokens, Slack tokens, Google API keys, Stripe live/restricted
  keys, common `sk-` API keys, and `Authorization: Bearer` or `Basic` values.
- A high-entropy rule for contiguous runs of letters, digits, and base64/hex
  punctuation (`+`, `/`, `=`, `_`, `-`) of at least 24 bytes that contain at
  least one letter and one digit and have a character entropy of at least 3.5
  bits per byte. This catches random hex and base64 values while leaving
  ordinary prose and short identifiers alone.

Matches from both rules are reduced to non-overlapping spans, preferring the
earliest and then the longest match, and each span is replaced with the fixed
placeholder `[redacted]`. The count is the number of spans replaced. The
scanner never returns or logs the matched value.

`redaction.allow` entries are regular expressions. A candidate is kept when an
entry matches the whole candidate, checked by finding a match whose start is
zero and whose end is the candidate length; a partial match does not exempt it.
Allowlist patterns are compiled once and do not alter the placeholder or count
for any other candidate.

### D3. Telling the model

The prompt builders carry a fixed rule in `llm.SystemPrompt` and
`llm.RerankPrompt`: text written as `[redacted]` was removed before the prompt
reached the model, and the model must not guess or restore it. The placeholder
and instruction are present in every prompt; only remote prompts can contain
redacted passages. This avoids changing the prompt shape per request and keeps
the prompt counting deterministic. The system and re-ranking prompts are part
of the token count and tests that assert their text are updated with the
implementation.

### D4. Reporting the count and telling the reader

`ask.Options` gains an optional redactor interface. The service accumulates the
count of values replaced in requests actually sent: re-ranking contributes only
when the call is sent after the fit check, and the answer contributes the
counts of the first `len(prompt.Sources)` offered sources, since later ones
were dropped by the budget and never sent. `ask.Outcome` carries `Redacted int`
for all outcomes after a request was made; early failures and local or loopback
questions leave it zero.

A shared sentence builder in `internal/session` (beside the re-ranking note
builder) turns the count into a warning such as `Secret text was redacted
before sending to the model: 2 values replaced with [redacted]. Add a safe
pattern to redaction.allow to keep it.` It never includes a value, path, or
locator. The terminal chat adds this as a warning note on the exchange when an
outcome carries a positive count. `ask` adds it with its existing warning path
when the outcome has a positive count, so the sentence is on standard error and
in the JSON `warnings` array; with `--quiet` it remains, as warnings do. No
count means no sentence.

### D5. The allowlist setting

Add an optional `Redaction *Redaction` section to `config.Config` with
`json:"redaction,omitempty"` and `Allow []string` mapped to `json:"allow"`.
It follows the optional file-only pattern of `tui`: absent means no patterns,
it is edited in the file only, and `config set` starts from the existing file
and keeps it.

`Normalize` validates that the list has at most 100 entries, each entry is not
empty, has at most 256 characters, and compiles as a Go regular expression;
errors name `redaction.allow` and quote no secret value. The `config` text adds
a `redaction` row (`allow 2 patterns`, or `allow none (default)` when absent),
and the configuration document carries the `redaction` object when the file
sets it. `config set` has no flag for it and preserves it.

### D6. Fitting, counting, and logging

Redaction happens before prompt fitting and before the egress recorder is
called. For an answer, the redacted copies are passed to `llm.BuildPrompt`, so
the token cost, the whole-source fit decision, and the egress line's token
count all describe the redacted request. For re-ranking, the redacted copies
are placed in `llm.RerankPassage` before `llm.RerankMessages` and
`llm.RerankFits`/`llm.RerankTokens`, so the same holds for that call. Redaction
can shorten a passage enough for it to fit; the fit uses the redacted copy, and
the source remains whole.

No index, index metadata, conversation store, or citation text is changed.
The local exchange still holds the original hit and citation text; only the
prompt message copies passed to the model are redacted.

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
  fixed system prompt; the token budget and prompt tests are updated to the new
  prompt text.
- **Regex allowlist validation** → allowlist entries are compiled with Go's
  linear-time regular expressions and bounded in count and length, so a bad or
  expensive pattern is refused or bounded at config validation.

## Migration Plan

None. The `redaction` section is optional, absent files keep their behavior,
the configuration version does not change, and no index or session data is
migrated. Rolling back removes the scan and the optional section; the existing
index and conversations remain usable.
