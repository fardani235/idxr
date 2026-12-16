# Spec Delta

## ADDED Requirements

### Requirement: The redaction allowlist can be set

The configuration SHALL accept an optional `redaction` section with an `allow`
list of regular-expression strings. Absent, null, an empty section, or an empty
list mean no patterns. Each entry SHALL be a non-empty string of at most 256
bytes, and the list SHALL hold at most 100 valid Go regular expressions.
Invalid shapes or values SHALL be refused naming `redaction.allow`, without
quoting the rejected pattern. `config set` SHALL keep the section.

#### Scenario: No allowlist

- **WHEN** the file has no `redaction` section, has a null section, or has an
  empty section or list
- **THEN** the configuration is valid and no value is allowlisted

#### Scenario: Valid patterns

- **WHEN** the file lists regular expressions in `redaction.allow`
- **THEN** the configuration is valid and the list is kept

#### Scenario: A wrong JSON shape

- **WHEN** `redaction` is not an object, `allow` is not a list, or an entry is
  not a string
- **THEN** the file is refused with a message naming `redaction.allow`

#### Scenario: An invalid pattern

- **WHEN** an entry is empty, longer than 256 bytes, or not a valid Go regular
  expression
- **THEN** the file is refused naming `redaction.allow`, without quoting the
  pattern

#### Scenario: Too many patterns

- **WHEN** the list holds more than 100 entries
- **THEN** the file is refused with an error naming `redaction.allow`

#### Scenario: Another setting is written

- **WHEN** `config set` changes an unrelated setting
- **THEN** the `redaction` section is kept unchanged

### Requirement: The config command shows the allowlist

`idxr config` SHALL show the effective allowlist on a `redaction` line: `allow
none (default)` when empty, `allow 1 pattern` for one, and `allow N patterns`
for more. Its configuration JSON document SHALL include the `redaction` object
with its `allow` list when the file sets a non-null section, and omit the object
otherwise.

#### Scenario: A configured allowlist

- **WHEN** the file holds two allowlist patterns
- **THEN** the text form shows `allow 2 patterns` and the JSON document carries
  the two patterns

#### Scenario: One pattern

- **WHEN** the file holds one allowlist pattern
- **THEN** the text form shows `allow 1 pattern`

#### Scenario: An absent or empty allowlist

- **WHEN** the effective allowlist is empty
- **THEN** the text form shows `allow none (default)`

#### Scenario: An absent section in JSON

- **WHEN** the file has no `redaction` section or it is null
- **THEN** the configuration JSON document holds no redaction key

### Requirement: An invalid allowlist fails like another invalid setting

A file whose `redaction.allow` is invalid SHALL fail to load like any other
invalid configuration. `idxr config` SHALL exit 1 and name `redaction.allow` in
the error; with `--json` the document SHALL set `error`, hold `config` null,
and hold an empty `problems` list.

#### Scenario: An invalid allowlist is reported

- **WHEN** `idxr config` reads a file with an invalid allowlist pattern
- **THEN** it exits 1 naming `redaction.allow`, and its JSON document has
  `error`, `config` null, and `problems` empty
