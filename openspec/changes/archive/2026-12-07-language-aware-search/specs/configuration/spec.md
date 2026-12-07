# Spec Delta

## ADDED Requirements

### Requirement: The search tokenizer can be set

The configuration SHALL accept `search.tokenizer` with `english`, `unicode`,
or `trigram`; `english` SHALL be the default. It SHALL be reachable with
`--tokenizer` and `IDXR_TOKENIZER`, shown by `idxr config`, and written by
`idxr config set`. An unknown value SHALL be rejected with the setting named.
Changing it SHALL NOT change the folder or the other settings.

#### Scenario: The default is shown

- **WHEN** `idxr config` runs without the setting
- **THEN** it shows `english` as the search tokenizer

#### Scenario: The setting is written

- **WHEN** `idxr config set --tokenizer unicode` runs
- **THEN** the file holds `unicode`, and the next read uses it

#### Scenario: An unknown tokenizer

- **WHEN** the tokenizer is not `english`, `unicode`, or `trigram`
- **THEN** the configuration is rejected, and the problem names the setting

#### Scenario: The other settings are kept

- **WHEN** `idxr config set --tokenizer trigram` runs
- **THEN** the folder, the chat settings, and the embedding settings are
  unchanged
