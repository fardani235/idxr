# Tasks

## 1. The redaction package

- [ ] 1.1 Add `internal/redact` with `New(allow []string) (*Redactor, error)` and `Redact(text string) (string, int)`: detect PEM private-key blocks, JSON Web Tokens, AWS access keys, GitHub, Slack, Google, Stripe, and `sk-` API keys, bearer and basic authorization values, and high-entropy runs (at least 24 bytes, letter and digit, entropy at least 3.5 bits per byte); replace each non-overlapping match with `[redacted]`; return the number of spans replaced. Verify every key family, random hex and base64 values, ordinary prose unchanged, overlapping matches counted once, placeholder and count, and that the matched value is not in any returned message.
- [ ] 1.2 Add whole-candidate allowlist matching: a candidate is kept only when an allowlist regular expression matches its whole span, not a substring. Verify a known-safe example remains unchanged, a second secret in the same text is redacted, a partial match does not exempt, and invalid allowlist patterns are refused without being echoed as a secret.
- [ ] 1.3 Add table-driven and fuzz tests for the scanner: deterministic results, prefix/suffix boundaries across line breaks and tags, no panic or rune splitting on invalid UTF-8, bounded work on long strings, and no change to the input string.

## 2. Configuration allowlist

- [ ] 2.1 Add optional `redaction.allow` to `internal/config`: absent means none; accept a list of strings; validate at most 100 entries, each non-empty and at most 256 characters and a valid Go regular expression; reject any other value naming `redaction.allow`; keep `config set` leaving it unchanged and do not bump the configuration version. Verify missing, valid, empty, invalid, too-long, too-many, and preserved-on-set cases.
- [ ] 2.2 Show the allowlist in `idxr config`: a `redaction` text row showing the pattern count and `(default)` when absent, the `redaction` object in the JSON configuration when set, and an invalid pattern as a problem with status 1. Update config help and tests for the new row/document and README asserts.

## 3. Prompt redaction

- [ ] 3.1 Add the fixed `[redacted]` instruction to `llm.SystemPrompt` and `llm.RerankPrompt`: text written as `[redacted]` was removed before reaching the model, and the model must not guess or restore it. Update the prompt, rerank, budget, and token tests for the new prompt text and token counts.
- [ ] 3.2 Wire a redactor through `internal/session` and `internal/ask`: build it only for a remote chat backend whose endpoint is not on this machine; carry it in `ask.Options`; redact offered source `Text` and `Heading` copies before `llm.BuildPrompt`; redact clipped re-ranking passage `Text` and `Heading` copies before `llm.RerankMessages`/fit; leave the original `search.Hit` text, local citations, index, and stored conversation unchanged; return zero redaction for local and loopback remote chat. Verify remote prompts hold `[redacted]`, local and loopback prompts and notices do nothing, re-ranking uses redacted text, local citations and index files stay original, and repeated questions redact identically.
- [ ] 3.3 Count only values actually sent and carry the count on `ask.Outcome`: sum replacements for the answer sources that survive prompt fitting and for the re-ranking call when it is sent, not for dropped sources or failed fit attempts; set zero for local, loopback, early failure, and no-redaction outcomes. Verify prompt/rerank fit uses redacted length, egress token count and prompt cost match the redacted messages, and dropped sources do not contribute to the count.

## 4. Reader notice

- [ ] 4.1 Add one shared warning sentence builder for the redaction count naming the number of values replaced and `redaction.allow`, with no secret, path, or locator, and no sentence for zero. Show it as a warning note on the terminal chat exchange and as an `ask` warning on standard error and in the JSON `warnings` list (not hidden by `--quiet`). Verify the chat note, `ask` text and JSON warning, exact sentence, count singular/plural, no secret in output or document, and absence when no redaction occurs.
- [ ] 4.2 Update `ask` help, `config` help, and README documentation: what is redacted, remote-only behavior, model placeholder, reader notice, `redaction.allow` regular expressions and whole-candidate rule, limits, local citations unchanged, and the out-of-scope boundaries (questions, history, remote embeddings); verify the documented examples and README tests pass.

## 5. Integration checks

- [ ] 5.1 Run `gofmt -l cmd internal`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, the Windows and macOS cross-builds, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/redact ./internal/ask ./internal/config ./cmd/idxr ./internal/tui`. Verify all pass.
- [ ] 5.2 Run `openspec validate secret-redaction --strict`, `openspec validate --all --strict`, and `openspec validate --archived --strict`. Verify all pass.

## Workflow follow-up

- Review the change before implementation.
- Apply the change, then archive it after review and verification.
