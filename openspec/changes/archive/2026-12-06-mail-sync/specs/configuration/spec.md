# Spec Delta

## ADDED Requirements

### Requirement: The mail account can be set

The configuration SHALL accept a `mail` section with an account address and an
output folder. Both SHALL be reachable with `--mail-address` and `--mail-folder`
and with `IDXR_MAIL_ADDRESS` and `IDXR_MAIL_FOLDER`, shown by `idxr config`, and
written by `idxr config set` and `idxr mail setup`.

#### Scenario: The mail settings are shown

- **WHEN** `idxr config` runs
- **THEN** it shows the mail address and the mail folder, and says when the
  folder is the default

#### Scenario: The settings are written

- **WHEN** `idxr config set --mail-address a@example.com --mail-folder /tmp/mail` runs
- **THEN** the file holds both values, and the next read uses them

### Requirement: The default mail folder

An empty mail folder SHALL mean the default: the user data directory on Linux
(`$XDG_DATA_HOME` or `~/.local/share`), `~/Library/Application Support` on
macOS, or the user configuration directory on Windows, under
`idxr/mail/<address>`. The default SHALL be accepted even when the
configuration directory is its parent. A `~` in the folder SHALL be expanded
and stored as an absolute path.

#### Scenario: The default is used

- **WHEN** the mail folder is empty
- **THEN** the sync uses the default directory for the address

#### Scenario: The default is inside the configuration directory

- **WHEN** the operating system puts the default under the configuration
  directory, as macOS and Windows do
- **THEN** the default is accepted and the configuration is not rejected

#### Scenario: A home path is expanded

- **WHEN** the mail folder is `~/mail`
- **THEN** it is stored as the absolute path under the home directory

### Requirement: An unusable mail setting is rejected

An address SHALL be one bare address, without a display name. A folder that the
user names SHALL be absolute after `~` expansion, and SHALL NOT be the indexed
folder, be inside it, or contain it. It SHALL NOT be inside the tool's cache
directory, or inside the tool's configuration directory unless it is the
default mail folder. It SHALL NOT contain the cache or configuration
directory. A folder that is absolute but does not exist SHALL be accepted,
because the first sync creates it.

#### Scenario: A display name is not an address

- **WHEN** the mail address is `Person <a@example.com>`
- **THEN** the configuration is rejected, and the problem names the setting

#### Scenario: The folder overlaps the notes folder

- **WHEN** the mail folder is the indexed folder, inside it, or contains it
- **THEN** the configuration is rejected, and the problem names both folders

#### Scenario: The folder is inside the cache

- **WHEN** a folder the user names is inside the tool's cache directory
- **THEN** the configuration is rejected, and the problem names the directory

#### Scenario: The folder is inside the configuration directory

- **WHEN** a folder the user names, other than the default, is inside the
  tool's configuration directory
- **THEN** the configuration is rejected, and the problem names the directory

#### Scenario: The folder contains idxr's own directory

- **WHEN** the mail folder contains the cache or configuration directory
- **THEN** the configuration is rejected, and the problem names the directory

#### Scenario: The folder may not exist yet

- **WHEN** the mail folder is absolute but does not exist
- **THEN** the configuration is accepted, and the folder is created on the
  first sync
