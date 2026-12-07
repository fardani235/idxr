# configuration Specification

## Purpose

Defines the configuration file, its version and migration, the effective
settings built from defaults, file, environment, and flags, and the command
that shows, validates, and writes the file without a terminal.

## Requirements

### Requirement: The configuration file has a version

The configuration file SHALL record a version. A file without one SHALL be
migrated when it is read; a file written by a newer build SHALL be refused,
with its version named; every write SHALL record the current version and keep
keys this build does not know.

#### Scenario: An old file is migrated

- **WHEN** a file without a version is read
- **THEN** it is usable, and the next write records the current version and
  keeps every unknown key it held

#### Scenario: A newer file is refused

- **WHEN** the file records a version newer than this build knows
- **THEN** the tool refuses it, names the version, and writes nothing

#### Scenario: Unknown keys survive a write

- **WHEN** the file holds a key this build does not know and the file is
  written again
- **THEN** that key is still there, with the same value

### Requirement: Effective settings

The config command and the non-interactive commands SHALL build their settings
from the defaults, then the file, then environment variables, then their
flags, in that order. Showing or validating the settings SHALL NOT write the
file.

#### Scenario: The environment overrides the file

- **WHEN** an environment variable names a folder and the file names another
- **THEN** the effective settings use the environment's folder

#### Scenario: A flag overrides the environment

- **WHEN** a flag and an environment variable set the same value
- **THEN** the effective settings use the flag

#### Scenario: Showing changes nothing

- **WHEN** the settings are shown
- **THEN** the file's content and modification time are unchanged

### Requirement: The config command

`idxr config` SHALL print the effective settings and validate them: exit 0
when they are usable, 1 when they are not, and 2 on a usage error. With
`--json` it SHALL write one document carrying `version`, `command`, `ok`,
`config`, `problems`, and `error`.

#### Scenario: Usable settings

- **WHEN** the folder exists and every value is valid
- **THEN** the settings are printed, `ok` is true, and the status is 0

#### Scenario: Unusable settings

- **WHEN** the folder is missing or a value is invalid
- **THEN** the problem is printed, `ok` is false, and the status is 1

#### Scenario: The document for a script

- **WHEN** `idxr config --json` runs
- **THEN** standard output holds one document with the effective settings and
  the problems, and nothing else

### Requirement: The config set command

`idxr config set` SHALL write the configuration from its flags and the
environment over the current file. It SHALL write atomically with mode 0600,
keep unknown keys, record the current version, and refuse an invalid result, a
folder that cannot be used, or a folder that holds the cache or configuration
directory, leaving the file unchanged.

#### Scenario: A file is written

- **WHEN** `config set` names a valid folder and values
- **THEN** the file holds them with the current version, mode 0600, and its
  unknown keys

#### Scenario: An invalid set writes nothing

- **WHEN** `config set` names a folder that does not exist
- **THEN** the status is 1 and the file is unchanged

#### Scenario: A folder that holds the cache is refused

- **WHEN** the folder contains idxr's cache or configuration directory
- **THEN** the command refuses and names the folder

### Requirement: The config command does not confirm sending

The config command SHALL NOT record that a remote configuration was
confirmed. The non-interactive commands SHALL keep refusing to send until the
setup screen confirmed the folder, and `config set` SHALL say so.

#### Scenario: A remote configuration is written

- **WHEN** `config set` chooses a remote backend
- **THEN** the file holds it and the command says the setup screen must
  confirm the folder before anything is sent

#### Scenario: The commands still refuse

- **WHEN** `index` runs on a folder the setup screen never confirmed
- **THEN** it refuses with the setup hint and sends nothing

### Requirement: Validation contacts nothing

Validation SHALL NOT contact a model service, read the keyring, or send
anything. It SHALL check the stored values, the URLs, the settings, and the
folder.

#### Scenario: A remote configuration with no key

- **WHEN** the settings name a remote endpoint and no key is present
- **THEN** validation reports what it can without a request to the endpoint
  and without reading the keyring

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

### Requirement: The embedding price can be set

`search.embedding_price_per_million` SHALL accept a number of US dollars per
million tokens, where 0 means the price is not set and is the default. It SHALL
be reachable with `--embed-price` and `IDXR_EMBED_PRICE`, shown by `idxr
config`, and written by `idxr config set`. A negative, non-numeric, or
non-finite value, and a value above 1,000,000, SHALL be rejected with the
setting named.

#### Scenario: The default is shown

- **WHEN** `idxr config` runs without the setting
- **THEN** it shows 0 on the search row, whatever the search mode

#### Scenario: The setting is written

- **WHEN** `idxr config set --embed-price 0.02` runs
- **THEN** the file holds 0.02, and the next read uses it

#### Scenario: An unusable value

- **WHEN** the price is negative or is not a number
- **THEN** the configuration is rejected, and the problem names the setting

#### Scenario: A price no provider charges

- **WHEN** the price is above 1,000,000 US dollars per million tokens
- **THEN** the configuration is rejected, and the problem names the setting
  and the range

#### Scenario: The other settings are kept

- **WHEN** `idxr config set --embed-price 0.13` runs
- **THEN** the folder, the chat settings, and the embedding model are unchanged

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
