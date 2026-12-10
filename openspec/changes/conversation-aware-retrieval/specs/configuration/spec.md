# Spec Delta

## ADDED Requirements

### Requirement: The relevance floor can be set

`search.min_cosine` SHALL accept a number from 0 to 1, where 0 means the floor
follows the embedding model and is the default. It SHALL be reachable with
`--min-cosine` and `IDXR_MIN_COSINE`, shown by `idxr config`, and written by
`idxr config set`. A negative, non-numeric, or above-one value SHALL be rejected
with the setting named.

#### Scenario: The default is shown

- **WHEN** `idxr config` runs without the setting
- **THEN** it shows 0 as the relevance floor, meaning automatic

#### Scenario: The setting is written

- **WHEN** `idxr config set --min-cosine 0.35` runs
- **THEN** the file holds 0.35, and the next question uses it

#### Scenario: An unusable value

- **WHEN** the value is negative or is not a number
- **THEN** the configuration is rejected, and the problem names the setting

#### Scenario: A value above one

- **WHEN** the value is above 1
- **THEN** the configuration is rejected, and the problem names the setting and
  the range

#### Scenario: The other settings are kept

- **WHEN** `idxr config set --min-cosine 0.4` runs
- **THEN** the folder, the chat settings, and the other search settings are
  unchanged
