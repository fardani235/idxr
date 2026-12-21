# Spec Delta

## ADDED Requirements

### Requirement: Per-workspace search and OCR overrides

A workspace SHALL accept optional `search` and `ocr` objects. `search` SHALL
accept `mode`, `embedding_backend`, `embedding_model`,
`remote_embedding_model`, `tokenizer`, `rerank`, `min_cosine`, and
`embedding_price_per_million`; `ocr` SHALL accept `language`. Absent, empty,
or empty-string values SHALL inherit. Explicit values SHALL override,
including `0` and `off`. Null sections and keys SHALL be refused. Keys SHALL
match ignoring case; known keys save lowercase, unknown keys keep spelling.

#### Scenario: Workspace overrides are read

- **WHEN** a workspace entry sets `search.mode` to `hybrid`, `search.tokenizer`
  to `unicode`, and `ocr.language` to `ind+eng`
- **THEN** the configuration loads with those stored workspace overrides

#### Scenario: Absent and empty values inherit

- **WHEN** a workspace override omits a key, gives an empty object, or gives an
  empty string
- **THEN** that key inherits the global setting

#### Scenario: Null values are refused

- **WHEN** a workspace sets `search` or `ocr` to null, or sets a key inside
  either object to null
- **THEN** the configuration is refused naming the workspace and setting

#### Scenario: Explicit zero and off override

- **WHEN** the global `search.min_cosine` is 0.35, `search.rerank` is `on`, and
  `search.embedding_price_per_million` is 0.1, and a workspace sets
  `min_cosine` to 0, `rerank` to `off`, and `embedding_price_per_million` to 0
- **THEN** that workspace uses the automatic floor, re-ranking off, and price 0

#### Scenario: Explicit on overrides global off

- **WHEN** the global `search.rerank` is `off` and a workspace sets `rerank` to
  `on`
- **THEN** that workspace uses re-ranking on

#### Scenario: Removing a key clears an override

- **WHEN** a workspace override key is removed from the file
- **THEN** that setting inherits the global value again

#### Scenario: Unknown keys are preserved with their spelling

- **WHEN** a workspace override holds a key this build does not know and the
  configuration is saved
- **THEN** that key keeps its original spelling and remains in the workspace
  entry

#### Scenario: Keys are matched ignoring case

- **WHEN** a workspace override spells a known key in another letter case
- **THEN** it is read as that key and saved under the canonical lowercase key

#### Scenario: Duplicate case spellings are refused

- **WHEN** one workspace override object holds two spellings of a known key
  that differ only in case
- **THEN** the configuration is refused naming the workspace and setting

#### Scenario: Saved form drops empty values and empty objects

- **WHEN** a workspace entry has an empty-string override key or an empty
  `search` or `ocr` object and the configuration is saved
- **THEN** the empty key and empty object are omitted from the saved file and
  JSON documents

#### Scenario: Configuration version is unchanged

- **WHEN** a configuration with workspace overrides is saved
- **THEN** the file keeps version 2 and workspaces without overrides load as
  before

### Requirement: Per-workspace override validation

Each workspace override SHALL be validated by the same rules as the
corresponding global setting. Wrong shapes, null sections or keys, duplicate
case spellings, whitespace-only strings, invalid model names, and invalid
values SHALL refuse the configuration and name the workspace and setting in a
safe, single-line, bounded message. An invalid override in any workspace,
selected or not, SHALL refuse loading. Unknown keys SHALL be ignored by
validation and preserved on save.

#### Scenario: Invalid workspace override

- **WHEN** a workspace entry sets an unknown tokenizer, search mode, embedding
  backend, re-ranking value, out-of-range floor or price, invalid model name,
  or invalid OCR language
- **THEN** loading or validating the configuration fails naming the workspace
  and setting, and no model or keyring is contacted

#### Scenario: Wrong override shape

- **WHEN** `search` or `ocr` is not an object, or a string key is given a
  number, array, boolean, or object, or a numeric key is given a string, array,
  or object
- **THEN** the configuration is refused naming the workspace and setting

#### Scenario: Whitespace-only override

- **WHEN** a workspace override holds only white space
- **THEN** it is refused as invalid and is not treated as empty

#### Scenario: Invalid override in a non-selected workspace

- **WHEN** `idxr config --workspace good` runs while another workspace has an
  invalid override
- **THEN** loading fails naming the other workspace and setting

#### Scenario: Invalid override in config JSON

- **WHEN** `idxr config --json` runs with an invalid workspace override
- **THEN** the status is 1, `error` is set, `config` is null, and `problems` is
  empty

#### Scenario: Valid overrides are accepted

- **WHEN** every workspace override uses values the global settings accept
- **THEN** the configuration loads and validates without error

### Requirement: Workspace override precedence

Effective settings SHALL layer values in this order: defaults, global
configuration file, selected workspace overrides, environment variables, and
flags. Workspace overrides SHALL be part of the file layer. A workspace
override SHALL apply only when a workspace is selected and no folder for one
run replaces it. A folder given for one run SHALL use global settings, even
when a workspace names that folder. Explicit environment variables and flags
SHALL win over workspace overrides.

#### Scenario: Workspace override beats global file

- **WHEN** the active workspace sets `search.tokenizer` to `unicode` and the
  global file sets `english`
- **THEN** the run uses `unicode` for that workspace

#### Scenario: Environment or flag beats workspace override

- **WHEN** a workspace sets `search.mode` to `hybrid` and `IDXR_SEARCH` or
  `--search` sets `keyword`
- **THEN** the run uses `keyword`

#### Scenario: Named workspace selects its overrides

- **WHEN** `--workspace work` selects a workspace with a different embedding
  model and OCR language
- **THEN** the run uses the work workspace's settings and leaves the active
  workspace unchanged

#### Scenario: Folder-only run uses global settings

- **WHEN** `--folder`, `IDXR_FOLDER`, a positional folder for `index` or
  `watch`, or a terminal folder argument gives a folder for one run
- **THEN** the run uses the global settings and no workspace override

#### Scenario: Folder-only run on a workspace folder

- **WHEN** a folder-only run targets a folder that a workspace also names
- **THEN** it uses global settings; the next workspace run uses the workspace
  overrides and the existing rebuild, re-embedding, or re-OCR rule applies if
  effective settings differ

#### Scenario: Config workspace with folder override

- **WHEN** `idxr config --workspace work --folder /tmp` runs, or `IDXR_FOLDER`
  is set with `--workspace work`
- **THEN** it shows the folder override with global search and OCR values, not
  the work workspace overrides

### Requirement: Configuration commands show and preserve overrides

`idxr config` SHALL show the selected workspace's effective settings.
`idxr config --json` SHALL include effective top-level settings and stored
workspace override objects, omitting empty objects. `idxr config set` SHALL
write global settings, the setup screen SHALL show and edit global settings,
and workspace screen saves SHALL keep global settings unchanged; all SHALL
preserve workspace overrides. An effective workspace override SHALL never be
copied into global settings.

#### Scenario: Config shows active workspace values

- **WHEN** `idxr config` runs for an active workspace with overrides
- **THEN** the shown search and OCR values are that workspace's effective values

#### Scenario: Config shows an OCR-only override

- **WHEN** a workspace overrides only `ocr.language` and the global file has no
  `ocr` section
- **THEN** the text `ocr` row and `config.ocr` show the workspace's language

#### Scenario: Config JSON shows stored overrides

- **WHEN** `idxr config --json` runs with workspace overrides in the file
- **THEN** `config.search` and `config.ocr` hold effective values and
  `config.workspaces` holds each workspace's stored override objects, with
  empty override objects omitted

#### Scenario: Overrides row stays environment and flags only

- **WHEN** `idxr config` runs for a workspace with a search override
- **THEN** the `overrides` row names only environment variables and flags

#### Scenario: Config set does not flatten overrides

- **WHEN** `idxr config set` runs with no search or OCR flags or environment
  variables while the active or selected workspace has overrides
- **THEN** global search and OCR settings are unchanged and the workspace
  overrides remain

#### Scenario: Config set remote warning uses global settings

- **WHEN** a workspace override enables remote embeddings while the global
  configuration uses local embeddings
- **THEN** `idxr config set` writes the global local settings and shows no
  remote warning from the workspace override

#### Scenario: Setup screen shows stored global values

- **WHEN** the setup screen opens while the active workspace has search or OCR
  overrides
- **THEN** it shows the stored global search and OCR values, and saving without
  changes does not copy the workspace overrides into global settings

#### Scenario: Setup screen preserves overrides

- **WHEN** the setup screen saves an unrelated setting while the active
  workspace has overrides
- **THEN** the global setting changes and the stored workspace overrides remain

## MODIFIED Requirements

### Requirement: Effective settings

The config command and non-interactive commands SHALL build settings from
defaults, then the file, environment variables, and flags. The file layer
SHALL include selected workspace overrides after global values.
`IDXR_WORKSPACE` or `--workspace` SHALL select a workspace's folder;
`IDXR_FOLDER` or `--folder` SHALL be used for the run, not written, except
`contents`, which uses the workspace folder, refuses `--folder`, and ignores
`IDXR_FOLDER`. Showing or validating them SHALL NOT write the file.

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

#### Scenario: A workspace override is part of the file layer

- **WHEN** the selected workspace sets a search or OCR override and no
  environment variable or flag overrides it
- **THEN** the effective settings use the workspace's value

#### Scenario: The contents command uses the workspace

- **WHEN** `idxr contents` runs with `IDXR_FOLDER` set and no `--workspace`
- **THEN** the selected workspace's index is printed and the folder variable is
  ignored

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
- **THEN** its folder and its effective settings are shown, the file's active
  workspace is still marked, and the file is unchanged

#### Scenario: A folder for one run is shown

- **WHEN** `--folder` names a folder
- **THEN** `config.folder` is that folder and the file is unchanged

#### Scenario: A folder suppresses a workspace override in config

- **WHEN** `config` is given `--workspace work --folder /tmp`, or `--workspace
  work` with `IDXR_FOLDER` set
- **THEN** `config.folder` is the folder override, effective search and OCR
  values are global, and the stored work overrides remain in the file

#### Scenario: Another workspace's folder is missing

- **WHEN** a workspace other than the selected one names a missing folder
- **THEN** that folder is a problem and the status is 1

#### Scenario: There is no workspace

- **WHEN** the file holds no workspace
- **THEN** the problem names the setup screen and the status is 1

### Requirement: The config set command

`idxr config set` SHALL write the configuration from flags and the environment
over the current file. It SHALL preserve workspace overrides, write atomically
with mode 0600, keep unknown keys, record the version, and refuse an
invalid result, an unusable folder, a folder holding the cache or
configuration directory, or a folder another workspace names, leaving the file
unchanged. `--folder` SHALL set the folder of the `--workspace` workspace, or
of the active workspace when none is named.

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
- **THEN** that workspace's folder changes, its name stays, its overrides stay,
  and the active workspace is unchanged

#### Scenario: Another workspace is written

- **WHEN** `config set --workspace work --folder` runs
- **THEN** the work workspace's folder changes, its overrides stay, and the
  active workspace stays as it was

#### Scenario: The environment is written

- **WHEN** `IDXR_WORKSPACE` and `IDXR_FOLDER` are set for `config set`
- **THEN** that workspace's folder is written, its overrides stay, and the
  active workspace stays as it was

#### Scenario: Global flags do not flatten overrides

- **WHEN** `config set --workspace work --tokenizer trigram` runs while work
  overrides another search key
- **THEN** only the global tokenizer changes and work's overrides remain

#### Scenario: A folder another workspace names is refused

- **WHEN** `--folder` names a folder that another workspace already names
- **THEN** the status is 1 and the file is unchanged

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

#### Scenario: A workspace holds optional overrides

- **WHEN** a workspace entry includes optional `search` or `ocr` overrides
- **THEN** the workspace is valid and keeps those override objects

#### Scenario: The list is empty

- **WHEN** the list is empty and no folder is given
- **THEN** `config` reports a problem naming the setup screen and `index` and
  `ask` refuse with the setup hint
