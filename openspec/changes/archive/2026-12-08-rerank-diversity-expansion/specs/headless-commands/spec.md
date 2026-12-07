# Spec Delta

## ADDED Requirements

### Requirement: The ask document reports re-ranking

With `--json`, an `ask` document SHALL carry `reranked`, whether the re-ranking
call ran successfully, and `rerank_notice`, a short reason code when it did
not: `timeout`, `failed`, or `unreadable`. The notice SHALL be empty when the
call ran, and both fields SHALL be present whether re-ranking is off or on.

#### Scenario: Re-ranking is off

- **WHEN** `ask --json` answers with re-ranking off
- **THEN** the document says it did not re-rank, and the notice is empty

#### Scenario: Re-ranking runs

- **WHEN** `ask --json` answers with re-ranking on and the call succeeds
- **THEN** the document says it re-ranked, and the notice is empty

#### Scenario: Re-ranking falls back

- **WHEN** the call fails, times out, or returns an unreadable answer
- **THEN** the answer uses the fused order, `reranked` is false, and the
  notice is the matching code
