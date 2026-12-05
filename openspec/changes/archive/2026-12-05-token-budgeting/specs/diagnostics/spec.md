# Spec Delta

## ADDED Requirements

### Requirement: The chat model check names the context window

The chat model check SHALL report the context window the prompt is sized to and
where the number came from: the setting, the local service, the known model
table, or the fallback.

#### Scenario: The window and its source

- **WHEN** `idxr doctor` examines a configured chat model
- **THEN** the chat model check names the context window and its source
