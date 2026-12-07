# Spec Delta

## ADDED Requirements

### Requirement: Re-ranking can be turned on

`search.rerank` SHALL accept `off` or `on`, with `off` the default. It SHALL
be reachable with `--rerank` and `IDXR_RERANK`, shown by `idxr config`, and
written by `idxr config set`. A value that is neither `off` nor `on` SHALL be
rejected with the setting named.

#### Scenario: The default is off

- **WHEN** `idxr config` runs without the setting
- **THEN** it shows re-ranking as off

#### Scenario: The setting is turned on

- **WHEN** `idxr config set --rerank on` runs
- **THEN** the file holds `on`, and the next question re-ranks

#### Scenario: An unknown value

- **WHEN** the setting is neither `off` nor `on`
- **THEN** the configuration is rejected, and the problem names the setting

#### Scenario: The other settings are kept

- **WHEN** `idxr config set --rerank on` runs
- **THEN** the folder, the chat settings, and the search settings are
  unchanged
