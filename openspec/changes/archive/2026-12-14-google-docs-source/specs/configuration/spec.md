# Spec Delta

## ADDED Requirements

### Requirement: The Google account can be set

The configuration SHALL accept a `google` section with a client ID and an
account. Both SHALL be reachable with `--google-client-id` and
`--google-account` and with `IDXR_GOOGLE_CLIENT_ID` and `IDXR_GOOGLE_ACCOUNT`,
shown by `idxr config`, and written by `idxr config set` and `idxr google
setup`. The client secret and the refresh token SHALL be kept in the operating
system keyring, never in the file.

#### Scenario: The Google settings are shown

- **WHEN** `idxr config` runs
- **THEN** it shows the client ID and the account, or says they are not set

#### Scenario: The settings are written

- **WHEN** `idxr config set --google-client-id ID --google-account a@example.com` runs
- **THEN** the file holds both values, and the next read uses them

#### Scenario: The secret is not in the file

- **WHEN** `google setup` completes
- **THEN** the client ID and account are written to the file, and the client
  secret and refresh token are in the keyring

#### Scenario: The flags do not complete setup

- **WHEN** `idxr config set --google-client-id ID --google-account a@example.com` runs
- **THEN** the public values are stored, and `google sync` still asks for
  `idxr google setup`

### Requirement: An unusable Google setting is rejected

A client ID SHALL end in `.apps.googleusercontent.com`. An account SHALL be one
bare email address, without a display name. A configuration with no `google`
section, or with both values empty, SHALL be accepted as not set. A section
with only one of the pair SHALL be rejected. Validation SHALL NOT read the
keyring.

#### Scenario: A malformed client ID

- **WHEN** the client ID does not end in `.apps.googleusercontent.com`
- **THEN** the configuration is rejected, and the problem names the setting

#### Scenario: A display name is not an account

- **WHEN** the account is `Person <a@example.com>`
- **THEN** the configuration is rejected, and the problem names the setting

#### Scenario: One of the pair

- **WHEN** the section holds a client ID but no account, or the reverse
- **THEN** the configuration is rejected, and the problem names the missing
  value

#### Scenario: Google is not set

- **WHEN** the file has no `google` section
- **THEN** the configuration is accepted, and `google sync` says setup is
  needed

#### Scenario: Validation without the keyring

- **WHEN** `idxr config` validates a complete Google section
- **THEN** it does not read the keyring
