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

## Decisions made during apply

These were decided while the change was applied. Each is where the design
left a choice open, or where applying it as written would have left a secret
value, or a reader, uncovered.

### A1. Overlapping candidates are merged, not dropped

D2 reduces overlaps by earliest start and then longest span. Applied alone,
that drops a later candidate that only partly overlaps the chosen one, and
the end of it stays in the prompt: in `session_token_value_0001=eyJ….eyJ….sig`
the high-entropy run ends at the token's first dot, the JSON Web Token starts
inside it and goes on, and its payload and signature would be sent. A
candidate that overlaps the chosen span and reaches past it therefore
extends the span. The result is still one span, replaced and counted once,
and the allowlist is asked about the span as it is replaced. Candidates that
do not overlap are unchanged by this. The spec delta says so.

### A2. A private-key block the passage cut is still a block

A passage can end inside a key, or start inside one. The whole-block rule
then finds nothing, and the high-entropy rule leaves the last line of the
key, which is short. The private-key rule also takes a BEGIN line with the
body lines that follow it when there is no END line, and the base64 lines
that lead to an END line when there is no BEGIN line. BEGIN and END lines
are paired in one pass over the text: one expression for the whole block
looked for an END line again from every BEGIN line without one, which made
the scan quadratic on a text of many BEGIN lines.

### A3. Detector details the design left open

- `sk-` keys need 20 or more characters after the prefix; GitHub tokens 36
  (22 for `github_pat_`); Stripe keys 16; Slack tokens 10. Slack's
  incoming-webhook address is treated as a Slack token.
- An `Authorization` value is a candidate from eight characters up, after
  `Bearer` or `Basic` in any letter case, in a header line, a quoted shell
  argument, or a JSON member. Below eight it is a word in a sentence about
  the header far more often than a credential.
- A prefixed token must start at a word boundary, so `risk-…` is not `sk-…`.
- Every rule is ASCII, so a replacement cannot split a character.

### A4. The reader is told before a re-ranking request leaves

D5 carries the count on `Retrieved` and on the outcome. A question stopped
during the re-ranking call never emits `Retrieved`, and the terminal chat
settles a stopped question without waiting for its outcome, so a request
that had left would have gone unreported. `ask.Event` gains a kind,
`Redacted`, emitted once, just before a re-ranking request with at least one
replacement is sent. The terminal chat adds the note then and replaces its
text with the final number at `Retrieved`, so an exchange holds one note. A
stop reads the events the question had already sent, so the note is not lost
to a stop that arrives right behind the request. `ask` writes the warning at
`Retrieved`, and from the outcome when the question ended before that.

### A5. The clip of a re-ranking request lives in one place

D7 has `ask` clip the redacted passage before `llm.RerankMessages`, which
clips again and would have cut a placeholder the first clip kept whole.
`llm.RerankShown` is the one rule for how much of a text a request shows,
`RerankMessages` cuts with it, and `ask` uses it to count the replacements
that start before the cut. The redactor reports where its placeholders are
(`RedactMarked`), because counting the placeholder text would count one a
passage already holds, as a `Database` file can.

### A6. A remote chat client is not built without its redactor

`Session.Apply` builds the redactor before the chat client and installs both
together, so no path leaves a chat that sends off the machine and nothing to
scan what it is sent. An allowlist that does not compile fails `Apply` with
no chat client.

### A7. Configuration shapes the design did not name

- `"allow": null` inside the section is no list, like an absent `allow`.
- A key inside `redaction` that this build does not know is left alone and
  kept by a save, as in every other section.
- A pattern must compile on its own and inside the whole-candidate wrapper,
  so a pattern such as `a)|(?:b`, which only parses inside the wrapper, is
  refused.
- A refusal names the entry by its position and gives the parser's fixed
  reason (`missing closing )`), never the pattern.
- The allowlist is not part of the egress identity: editing it does not ask
  for a new confirmation. A pattern that matches everything turns the scan
  off for a configuration that was already confirmed. The README says so.

### A8. What the independent review found

A second reader attacked the change after it passed its own tests. The
wiring held; the scanner did not recognise several things. Each is fixed and
has a test named for it.

- **A value cut by the edge of a passage.** The chunker cuts long text by
  length, mid-token, and a passage is scanned alone, so the piece left in a
  passage had neither the shape nor the length of a secret and was sent. The
  text of a passage is now also scanned at its two ends: the run of letters,
  digits, base64 punctuation, and dots that touches the first or last byte
  is replaced when it is 8 bytes or more and holds a letter and a digit
  (`Redactor.RedactPassage`). Headings are not cut and keep the plain scan.
  The rule cannot tell a cut value from an identifier that ends a passage
  and replaces both; a piece under 8 bytes, or of letters only, is still
  sent. Scanning with the neighbouring passage would close that, and is a
  larger change to retrieval.
- **Padding lowered the entropy of a run below the floor.** D2 measures the
  complete run, so `key=000…0<value>` passed unscanned. A run is now also a
  candidate when any 32 bytes in a row inside it pass the rule.
- **A word boundary is not one after an underscore.** `id_AKIA…` was missed.
  A prefixed token now needs the start of the text or a byte that is not a
  letter or a digit before it.
- **An Authorization value ended at the first unusual byte.** It now runs to
  the next space or quote. Quoted values, escaped quotes, a line break after
  the colon, and `%20` after the scheme are read. A value still starts with a
  character a credential can start with, so `<token>` and `$TOKEN` are left.
- **A cut private key leaked its short last line** with escaped line breaks
  and no BEGIN line, with space at the end of lines, behind a quote mark, and
  on one line. The body and tail expressions read those layouts.
- **An encrypted token with an empty segment** was replaced in two pieces
  with its IV and tag left between. A segment may be empty.
- **The private-key rule was quadratic** on a text of header lines that hold
  a BEGIN marker. The body of a block without an END line is looked for only
  up to the next BEGIN line.
- **`\Q` without `\E` swallowed the whole-candidate wrapper** and was
  refused with a misleading reason. The wrapper goes around the parsed
  pattern.
- **`"Allow"` was passed over in silence.** The key is read whatever its
  letter case, as the decoder reads every other key.

- **A save could drop a list added by hand.** Like `tui`, the section was
  deleted from the file by a save whose configuration held none, as a
  terminal chat that read the file earlier does. A save now leaves a
  `redaction` section it does not hold where it is.

Left as it is, and said in the README: the count includes the answer prompt
when the question is stopped between the passages being reported and the
stream starting, so it can name a request that did not leave, never the
reverse.

### A9. Testing an endpoint that is not on this machine

A fake service at `127.0.0.1` is on this machine and is never scanned, so
the commands and the terminal chat could not be tested end to end against
it. `llmtest.OffMachine` reaches a fake service under a name in `idxr.test`
through the proxy and the certificate directory of the environment, which
the tool already honours. Nothing in the tool is switched off or hooked for
it.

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
