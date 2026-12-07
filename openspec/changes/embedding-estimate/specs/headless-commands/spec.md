# Spec Delta

## ADDED Requirements

### Requirement: The index document carries the embedding estimate

With `--json`, the `index` document SHALL carry an `embedding` object with
`passages`, `tokens`, `seconds`, `cost_usd`, `price_per_million`, and `remote`;
`seconds` is 0 when the time is unknown, and `cost_usd` and
`price_per_million` are 0 when no cost is shown. A result line on standard
error SHALL state the estimate before the first embedding request, and
`--quiet` SHALL NOT hide it.

#### Scenario: The estimate is in the document

- **WHEN** `idxr index --json` embeds passages
- **THEN** the document names the passages, tokens, seconds, cost, price, and
  whether the backend is remote

#### Scenario: The line comes before the requests

- **WHEN** a run is about to embed
- **THEN** the estimate is written before the first request, and before the
  first "embedded ... of ..." progress line

#### Scenario: Quiet keeps the estimate

- **WHEN** `idxr index --quiet` is about to embed
- **THEN** the estimate is still written, and the progress lines are not

#### Scenario: Nothing to embed

- **WHEN** every passage already has a vector
- **THEN** no estimate line is written, and the document's `embedding` value
  is null

#### Scenario: Ask estimates its re-embed

- **WHEN** `ask` brings the index up to date and passages must be embedded
- **THEN** the estimate is written before the first request, as `index` writes
  it
