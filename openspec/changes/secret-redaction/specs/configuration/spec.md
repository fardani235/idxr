# Spec Delta

## ADDED Requirements

### Requirement: The redaction allowlist can be set

The configuration SHALL accept an optional `redaction` section with an `allow`
list of regular-expression strings. Absent means no exception. Each entry SHALL
be non-empty, at most 256 characters, and a valid Go regular expression; the
list SHALL hold at most 100 entries. Invalid input SHALL be refused naming
`redaction.allow`. The setting SHALL be set by editing the file only, and
`config set` SHALL keep it.

#### Scenario: No allowlist

- **WHEN** the file has no `redaction` section
- **THEN** the configuration is valid and no value is allowlisted

#### Scenario: Valid patterns

- **WHEN** the file lists regular expressions in `redaction.allow`
- **THEN** the configuration is valid and the list is kept

#### Scenario: An invalid pattern

- **WHEN** an entry is empty, longer than 256 characters, or not a valid Go
  regular expression
- **THEN** the file is refused and the problem names `redaction.allow`

#### Scenario: Too many patterns

- **WHEN** the list holds more than 100 entries
- **THEN** the file is refused and the problem names `redaction.allow`

#### Scenario: Another setting is written

- **WHEN** `config set` changes an unrelated setting
- **THEN** the `redaction` section is kept unchanged

### Requirement: The config command shows the allowlist

`idxr config` SHALL show the allowlist on a `redaction` line with the number of
patterns, marked `(default)` when the file sets none, and SHALL include the
`redaction` object in the configuration JSON document when the file sets it. An
invalid entry SHALL be reported as a problem naming `redaction.allow`, with
status 1.

#### Scenario: A configured allowlist

- **WHEN** the file holds two allowlist patterns
- **THEN** the text form shows `allow 2 patterns` on the `redaction` line and
  the JSON document carries the two patterns

#### Scenario: An absent allowlist

- **WHEN** the file holds no `redaction` section
- **THEN** the text form shows the default and the JSON document holds no
  redaction key

#### Scenario: An invalid allowlist is reported

- **WHEN** `idxr config` reads a file with an invalid allowlist pattern
- **THEN** it exits 1 and names `redaction.allow` in the problems
