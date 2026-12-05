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
