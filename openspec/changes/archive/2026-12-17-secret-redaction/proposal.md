# Proposal

## Why

The egress log records that a request left the machine, but the passages sent
to a remote chat model still contain whatever secrets their notes hold: API
keys, tokens, private keys, or high-entropy values. A person who confirms a
remote model has agreed that passages leave the machine, not that every key
inside them must be sent as it is. The tool needs to hide those values in the
outbound prompt and make that hiding visible.

## What Changes

- Scan passage text and headings before they enter a remote chat prompt, and
  before they enter a remote re-ranking prompt, for common key shapes and
  high-entropy strings. Replace each match with `[redacted]`.
- Apply the scan only when the chat backend is a remote endpoint that is not
  on this machine. A local chat model and a remote endpoint on a loopback
  address are not scanned. Only the outbound prompt copies change; the index,
  local citations, in-memory exchange hits, and stored citation records keep
  the original text. The conversation store keeps citation places and answer
  text, not passage text.
- Tell the model in the prompt that `[redacted]` replaces removed text and that
  it must not guess the removed value.
- Tell the reader in the chat and in `ask` that secret text was redacted before
  sending, with the number of values replaced. The notice never contains a
  removed value. A question with no redaction shows no notice.
- Add an optional `redaction.allow` list of regular expressions in the
  configuration file. A candidate matched as a whole by an allowlist pattern is
  left unchanged; invalid or oversized entries are refused.
- Redact before prompt fitting, token counting, re-ranking fit, and the egress
  log, so the counts describe the request that was actually sent.
- Only the passage text and headings offered to a remote chat model are
  scanned. Questions, earlier conversation turns, and remote embedding
  batches are out of scope for this change and are sent unchanged.

## Capabilities

### New Capabilities

- `secret-redaction`: detection and replacement of secrets in passages sent to
  a remote chat or re-ranking model, the model and reader notices, the
  allowlist semantics, and the remote-only boundary.

### Modified Capabilities

- `configuration`: an optional `redaction.allow` list of regular expressions is
  validated, shown by the `config` command, and preserved by `config set`.

## Impact

- A new `internal/redact` package for pattern matching, high-entropy detection,
  allowlist matching, and counted replacements.
- `internal/ask`: redact copied sources and re-ranking passages, carry the
  redaction count through events and outcomes, and build prompts from the
  redacted copies.
- `internal/llm`: the prompt and re-ranking prompt text names `[redacted]` and
  tells the model not to guess it.
- `internal/session`, `internal/config`, `internal/tui`, and `cmd/idxr`: build
  the redactor for a remote chat session, expose the `redaction.allow` setting,
  and show the warning in the terminal chat and `ask` output.
- Tests for key shapes, high-entropy values, allowlist exceptions, local and
  loopback no-scan behavior, re-ranking, token and egress counts, reader
  notices, configuration validation, and the unchanged local index and
  citations.
- README, `config` help, and `ask` documentation. No new dependency, index
  schema change, or configuration version bump.
