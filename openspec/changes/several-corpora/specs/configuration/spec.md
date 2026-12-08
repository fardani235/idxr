# Spec Delta

## MODIFIED Requirements

### Requirement: The configuration file has a version

The configuration file SHALL record a version. A file without one SHALL be
migrated when it is read; a file written by a newer build SHALL be refused,
with its version named; every write SHALL record the current version and keep
keys this build does not know. A file from an earlier version that holds a
folder SHALL be migrated to one workspace named `default` for that folder; a
file with no folder becomes an empty list.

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

#### Scenario: A single folder becomes a workspace

- **WHEN** a version 1 file that names a folder is read and then written
- **THEN** the file records version 2 with one workspace named `default` for
  that folder, that workspace is active, and the top-level `folder` key is
  gone

#### Scenario: A folder that is not a string

- **WHEN** a version 1 file holds a `folder` that is neither a string nor null
- **THEN** the file is refused and the value is named

#### Scenario: An earlier file with no folder

- **WHEN** an earlier file holds no folder, or an empty one
- **THEN** it is migrated to an empty workspace list

#### Scenario: A file with a list and a folder

- **WHEN** a version 1 file holds both a `workspaces` list and a `folder`
- **THEN** the list is kept and the `folder` key is dropped

### Requirement: Effective settings

The config command and the non-interactive commands SHALL build their settings
from the defaults, then the file, then environment variables, then their
flags, in that order. A workspace named by `IDXR_WORKSPACE` or `--workspace`
SHALL select that workspace's folder; a folder named by `IDXR_FOLDER` or
`--folder` SHALL be used for that run and SHALL NOT be written by the run
commands. Showing or validating the settings SHALL NOT write the file.

#### Scenario: The environment overrides the file

- **WHEN** an environment variable names a folder and the file names another
- **THEN** the effective settings use the environment's folder, it wins over a
  workspace, and the file is unchanged

#### Scenario: A flag overrides the environment

- **WHEN** a flag and an environment variable set the same value
- **THEN** the effective settings use the flag

#### Scenario: The workspace variable selects a folder

- **WHEN** `IDXR_WORKSPACE` names a workspace
- **THEN** the effective settings use that workspace's folder and leave the
  active workspace as it is

#### Scenario: Showing changes nothing

- **WHEN** the settings are shown
- **THEN** the file's content and modification time are unchanged

### Requirement: The config command

`idxr config` SHALL print the effective settings and validate them: exit 0
when they are usable, 1 when they are not, and 2 on a usage error.
`config.folder` SHALL be the folder the settings use: the selected workspace's
folder, or the folder given for one run.

#### Scenario: The text form lists the workspaces

- **WHEN** `idxr config` runs
- **THEN** it lists every workspace, marks the file's active one, and marks the
  selected one when it differs

#### Scenario: Usable settings

- **WHEN** the selected workspace's folder exists and every value is valid
- **THEN** the settings are printed, `ok` is true, and the status is 0

#### Scenario: Unusable settings

- **WHEN** the selected workspace's folder is missing or a value is invalid
- **THEN** the problem is printed, `ok` is false, and the status is 1

#### Scenario: The document for a script

- **WHEN** `idxr config --json` runs
- **THEN** standard output holds one document with `version`, `command`, `ok`,
  `path`, `written`, `config`, `problems`, `warning`, and `error`, the workspace
  list and active name inside `config`, and nothing else

#### Scenario: Another workspace is shown

- **WHEN** `--workspace` names a workspace
- **THEN** its folder and the global settings are shown, the file's active
  workspace is still marked, and the file is unchanged

#### Scenario: A folder for one run is shown

- **WHEN** `--folder` names a folder
- **THEN** `config.folder` is that folder and the file is unchanged

#### Scenario: Another workspace's folder is missing

- **WHEN** a workspace other than the selected one names a missing folder
- **THEN** that folder is a problem and the status is 1

#### Scenario: There is no workspace

- **WHEN** the file holds no workspace
- **THEN** the problem names the setup screen and the status is 1

### Requirement: The config set command

`idxr config set` SHALL write the configuration from its flags and the
environment over the current file. It SHALL write atomically with mode 0600,
keep unknown keys, record the current version, and refuse an invalid result, a
folder that cannot be used, a folder that holds the cache or configuration
directory, or a folder another workspace names, leaving the file unchanged.
`--folder` SHALL set the folder of the workspace named by `--workspace`, or of
the active workspace when none is named.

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

#### Scenario: A fresh file gets a first workspace

- **WHEN** `config set --folder` runs while the file holds no workspace
- **THEN** one workspace named `default` is created with that folder and is
  active

#### Scenario: The active workspace's folder changes

- **WHEN** `config set --folder` runs while a workspace is active
- **THEN** that workspace's folder changes, its name stays, and the active
  workspace is unchanged

#### Scenario: Another workspace is written

- **WHEN** `config set --workspace work --folder` runs
- **THEN** the work workspace's folder changes and the active workspace stays
  as it was

#### Scenario: The environment is written

- **WHEN** `IDXR_WORKSPACE` and `IDXR_FOLDER` are set for `config set`
- **THEN** that workspace's folder is written and the active workspace stays as
  it was

#### Scenario: A folder another workspace names is refused

- **WHEN** `--folder` names a folder that another workspace already names
- **THEN** the status is 1 and the file is unchanged

### Requirement: An unusable mail setting is rejected

An address SHALL be one bare address, without a display name. A folder that the
user names SHALL be absolute after `~` expansion, and SHALL NOT be any
workspace's folder or the folder given for the run, be inside it, or contain
it. It SHALL NOT be inside the tool's cache directory, or inside the tool's
configuration directory unless it is the default mail folder. It SHALL NOT
contain the cache or configuration directory.

#### Scenario: A display name is not an address

- **WHEN** the mail address is `Person <a@example.com>`
- **THEN** the configuration is rejected, and the problem names the setting

#### Scenario: The folder overlaps the notes folder

- **WHEN** the mail folder is a workspace's folder, inside it, or contains it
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

## ADDED Requirements

### Requirement: The configuration holds named workspaces

The configuration SHALL hold an ordered list of workspaces, each with a name
and an absolute folder, and SHALL name the active workspace when the list is
not empty. A name SHALL be 1 to 64 characters of ASCII letters, digits, `.`,
`_`, or `-`, SHALL start with a letter or digit, and SHALL be unique ignoring
case. Two workspaces SHALL NOT name the same folder after cleaning. An active
name that is not in the list SHALL be read as the first workspace.

#### Scenario: A first workspace is saved

- **WHEN** the setup screen saves a folder on a machine with no workspace
- **THEN** the list holds one workspace named `default` with the resolved
  folder, and that workspace is active

#### Scenario: A duplicate name is refused

- **WHEN** a workspace is added with a name that differs only in case from an
  existing one
- **THEN** the change is refused and the configuration file is unchanged

#### Scenario: Two workspaces name one folder

- **WHEN** a workspace is added with a folder another workspace already names
- **THEN** the change is refused and the folder is named

#### Scenario: A folder is not absolute

- **WHEN** a workspace's folder is relative or starts with `~`
- **THEN** the configuration is refused and the folder is named

#### Scenario: The active name is not in the list

- **WHEN** the file names an active workspace that the list does not hold
- **THEN** the first workspace is used

#### Scenario: The list is empty

- **WHEN** the list is empty and no folder is given
- **THEN** `config` reports a problem naming the setup screen and `index` and
  `ask` refuse with the setup hint
