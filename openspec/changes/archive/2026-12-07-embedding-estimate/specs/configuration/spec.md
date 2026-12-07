# Spec Delta

## ADDED Requirements

### Requirement: The embedding price can be set

`search.embedding_price_per_million` SHALL accept a number of US dollars per
million tokens, where 0 means the price is not set and is the default. It SHALL
be reachable with `--embed-price` and `IDXR_EMBED_PRICE`, shown by `idxr
config`, and written by `idxr config set`. A negative, non-numeric, or
non-finite value, and a value above 1,000,000, SHALL be rejected with the
setting named.

#### Scenario: The default is shown

- **WHEN** `idxr config` runs without the setting
- **THEN** it shows 0 on the search row, whatever the search mode

#### Scenario: The setting is written

- **WHEN** `idxr config set --embed-price 0.02` runs
- **THEN** the file holds 0.02, and the next read uses it

#### Scenario: An unusable value

- **WHEN** the price is negative or is not a number
- **THEN** the configuration is rejected, and the problem names the setting

#### Scenario: A price no provider charges

- **WHEN** the price is above 1,000,000 US dollars per million tokens
- **THEN** the configuration is rejected, and the problem names the setting
  and the range

#### Scenario: The other settings are kept

- **WHEN** `idxr config set --embed-price 0.13` runs
- **THEN** the folder, the chat settings, and the embedding model are unchanged
