# Spec Delta

## ADDED Requirements

### Requirement: The interface motion can be set

The configuration SHALL accept a `tui.motion` value of `full`, `subtle`, or
`off`, read from the file only, and SHALL read an absent value as `full`. Any
other value SHALL be refused, with the setting named. The `config` command
SHALL show the effective level. The setting SHALL change only the screen.

#### Scenario: The default

- **WHEN** the file has no `tui.motion`
- **THEN** `idxr config` shows `full`, and the chat uses full motion

#### Scenario: Subtle

- **WHEN** the value is `subtle`
- **THEN** only the waiting line moves

#### Scenario: Off

- **WHEN** the value is `off`
- **THEN** no animation is drawn

#### Scenario: An unusable value

- **WHEN** the value is `fast`
- **THEN** the configuration is refused and the problem names the setting
