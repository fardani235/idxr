# Spec Delta

## ADDED Requirements

### Requirement: The model context can be set

The configuration SHALL accept `chat.context_tokens`, a whole number of tokens
where 0 means automatic. It SHALL be reachable with `--context-tokens` and
`IDXR_CONTEXT_TOKENS`, shown by `idxr config`, and written by `idxr config set`,
like the other settings.

#### Scenario: The setting is shown

- **WHEN** `idxr config` runs
- **THEN** it shows the chat context window, and that 0 means automatic

#### Scenario: The setting is written

- **WHEN** `idxr config set --context-tokens 32768` runs
- **THEN** the file records the number, and the next read uses it

#### Scenario: An unusable value

- **WHEN** the setting is negative
- **THEN** the configuration is rejected, and the problem names the setting
