# workspaces Specification

## Purpose

Defines the workspace command, how a run selects a workspace, and the terminal
switcher, so several named corpora are kept and switched without editing the
configuration file.

## Requirements
### Requirement: The workspace command

`idxr workspace` SHALL accept `list`, `add <name> <folder>`, `rename <old>
<new>`, `remove <name>`, and `use <name>`. Each subcommand that changes the
list SHALL write the configuration atomically and keep keys this build does not
know. `list` SHALL print the workspaces as text, and every subcommand with
`--json` SHALL write one document to standard output. The status SHALL be 0 on
success, 1 when the change cannot be made, and 2 on a usage error.

#### Scenario: List

- **WHEN** `idxr workspace list` runs
- **THEN** it prints every name and folder, marks the active workspace, and
  writes nothing

#### Scenario: No subcommand

- **WHEN** `idxr workspace` runs with no subcommand
- **THEN** the status is 2 and the message lists the subcommands

#### Scenario: Add to an empty list

- **WHEN** `add` names a usable folder and the list is empty
- **THEN** the workspace is added and made active

#### Scenario: Add a folder that cannot be used

- **WHEN** `add` names a folder that does not exist or holds idxr's own
  directories
- **THEN** the status is 1, the folder is named, and nothing is written

#### Scenario: Remove the active workspace

- **WHEN** the active workspace is removed
- **THEN** it is gone and the first remaining workspace is active

#### Scenario: Remove the last workspace

- **WHEN** the last workspace is removed
- **THEN** the list is empty and the next `index` or `ask` refuses with the
  setup hint

#### Scenario: Rename

- **WHEN** a workspace is renamed
- **THEN** the new name is stored, the active name follows it when it was the
  active workspace, and the folder and index are unchanged

#### Scenario: Rename to another spelling

- **WHEN** a workspace is renamed to the same name in another case
- **THEN** the new spelling is stored and the workspace stays active when it
  was

#### Scenario: Rename onto a used name

- **WHEN** the new name is used by another workspace, ignoring case
- **THEN** the status is 1, the name is named, and nothing changes

#### Scenario: Select a workspace

- **WHEN** `use` names an existing workspace
- **THEN** it becomes the active workspace and the file is written

#### Scenario: Select a missing workspace

- **WHEN** `use` names a workspace that does not exist
- **THEN** the status is 1 and the message names `idxr workspace list`

#### Scenario: Select a workspace whose folder is missing

- **WHEN** `use` names a workspace whose folder does not exist
- **THEN** the status is 1, the folder is named, and the active workspace is
  unchanged

### Requirement: A removed workspace keeps its data

`remove` SHALL NOT delete the workspace's folder or its index. Adding a
workspace that names a folder the cache already holds an index for SHALL find
that index.

#### Scenario: Remove and add again

- **WHEN** a workspace is removed and a workspace with the same folder is added
  again
- **THEN** the existing index is found; if the re-added workspace's effective
  settings match the index, no corpus is read again, and if they differ the
  existing rebuild, re-embedding, or re-OCR rule applies

#### Scenario: Remove and add with an OCR override

- **WHEN** a workspace with an OCR language override is removed and a workspace
  with the same folder is added without overrides
- **THEN** the index is found and the next run with OCR tools retries eligible
  PDFs if the global OCR language differs from the recorded one

#### Scenario: The folder is untouched

- **WHEN** a workspace is removed
- **THEN** its folder and every file in it are unchanged

### Requirement: A run selects one workspace

`index`, `ask`, `related`, `doctor`, `config`, `contents`, and `watch` SHALL
use the active workspace unless `--workspace NAME` or `IDXR_WORKSPACE` names
another. The flag SHALL win over the variable, and neither SHALL be saved.

#### Scenario: The flag selects

- **WHEN** `--workspace work` is given
- **THEN** the work folder is used and the active workspace is unchanged

#### Scenario: The variable selects

- **WHEN** `IDXR_WORKSPACE` names a workspace and no flag is given
- **THEN** that workspace is used

#### Scenario: The flag beats the variable

- **WHEN** the flag and the variable name different workspaces
- **THEN** the flag's workspace is used

#### Scenario: An unknown workspace is named

- **WHEN** `--workspace` or `IDXR_WORKSPACE` names a workspace that does not
  exist
- **THEN** the status is 1 and the message names `idxr workspace list`

#### Scenario: There is no workspace and no folder

- **WHEN** `index` or `ask` runs with an empty list and no folder
- **THEN** it refuses, names the setup screen, and writes no index

#### Scenario: There is no workspace but a folder is given

- **WHEN** `index` runs with an empty list and `--folder` names a folder
- **THEN** that folder is indexed for the run and the file is unchanged

#### Scenario: Contents selects a workspace

- **WHEN** `idxr contents --workspace work` runs
- **THEN** the work workspace's outline is printed and the active workspace is
  unchanged

#### Scenario: Related selects a workspace

- **WHEN** `idxr related --workspace work --path notes/plan.md --first-line 5`
  runs
- **THEN** the work workspace's index and effective settings are used and the
  active workspace is unchanged

#### Scenario: Watch selects a workspace

- **WHEN** `idxr watch --workspace work` runs
- **THEN** the work workspace's folder is watched and the active workspace is
  unchanged

### Requirement: A workspace and a folder are not mixed by a run

`index`, `ask`, `related`, `doctor`, `contents`, and `watch` SHALL refuse
`--workspace` together with a folder, as `--folder` or, for `index` and
`watch`, as the only argument, with a usage error (2). `contents` and
`related` SHALL refuse a folder even when no workspace is named. `config`
SHALL accept both and show the folder for that run; `config set` SHALL accept
both and write the folder into the named workspace.

#### Scenario: A workspace and a folder are given

- **WHEN** `--workspace` and a folder are given to `index`, `ask`, `related`,
  `doctor`, `contents`, or `watch`
- **THEN** the status is 2 and nothing runs

#### Scenario: Contents refuses a folder

- **WHEN** `contents --folder notes` runs without `--workspace`
- **THEN** the status is 2 and no tree is printed

#### Scenario: Related refuses a folder

- **WHEN** `related --folder notes` runs without `--workspace`
- **THEN** the status is 2 and no related lookup runs

#### Scenario: The config command accepts both

- **WHEN** `config` is given `--workspace` and a folder
- **THEN** it shows the selected workspace with that folder, uses global search
  and OCR values, and writes nothing

#### Scenario: An unknown workspace is named

- **WHEN** `--workspace` or `IDXR_WORKSPACE` names a workspace that does not
  exist
- **THEN** the status is 1 and the message names `idxr workspace list`

#### Scenario: There is no workspace and no folder

- **WHEN** `index` or `ask` runs with an empty list and no folder
- **THEN** it refuses, names the setup screen, and writes no index

#### Scenario: There is no workspace but a folder is given

- **WHEN** `index` runs with an empty list and `--folder` names a folder
- **THEN** that folder is indexed for the run and the file is unchanged

### Requirement: A folder for one run is not saved

A folder given as `--folder`, as the only argument to `index` or `watch`, or
through `IDXR_FOLDER` SHALL be used for that run and SHALL NOT be written to the
configuration, except on a first run, when there is no configuration and the
folder pre-fills setup. The index is the one the cache holds for that folder.

#### Scenario: Another folder is given

- **WHEN** a folder is given that no workspace names
- **THEN** it is indexed for that run and the configuration file is unchanged

#### Scenario: The variable is not saved

- **WHEN** `IDXR_FOLDER` names a folder
- **THEN** the run uses it and the configuration file is unchanged

#### Scenario: The first run

- **WHEN** the terminal starts with a folder argument and no configuration
- **THEN** setup opens with that folder, and saving it creates the first
  workspace

### Requirement: The terminal switches workspaces

The terminal chat SHALL open a workspace screen on `ctrl+g` that lists the
workspaces and marks the active one, and the setup screen SHALL open the same
screen. Selecting one SHALL save it as active and open that corpus. The screen
SHALL add, rename, and remove a workspace, and removing SHALL ask for
confirmation first.

#### Scenario: Switch

- **WHEN** a workspace is chosen on the screen
- **THEN** it is saved as active and its index opens

#### Scenario: A question is in flight

- **WHEN** a workspace is chosen while an answer is being written
- **THEN** the answer is stopped, the transcript is cleared, and the new corpus
  opens

#### Scenario: Add

- **WHEN** a name and a folder are entered on the screen
- **THEN** the workspace is saved and appears in the list

#### Scenario: Remove asks first

- **WHEN** removal is chosen
- **THEN** the screen asks for confirmation before anything is written

#### Scenario: Removal keeps the index

- **WHEN** removal is confirmed
- **THEN** the workspace is gone and its folder and index remain

### Requirement: Workspace search and OCR overrides

A workspace SHALL carry optional stored search and OCR overrides with its name
and folder. Every workspace command's `--json` document SHALL list workspaces
after the command and include each listed workspace's stored overrides when
non-empty, omitting empty objects and preserving explicit `0` and `off`.
`rename` SHALL keep overrides, `remove` SHALL drop them, and `add` SHALL start
without them. Overrides SHALL be edited in the configuration file; workspace
subcommands are unchanged.

#### Scenario: Workspace JSON documents show overrides

- **WHEN** `idxr workspace list --json`, `rename --json`, or `use --json` runs
  while a listed workspace holds overrides
- **THEN** its workspace object includes the stored `search` and `ocr` objects,
  with explicit `0` and `off` values preserved

#### Scenario: Workspace JSON lists the state after the command

- **WHEN** `idxr workspace add --json` runs, or `remove --json` removes a
  workspace that held overrides
- **THEN** the document lists the workspaces after the command; the added
  workspace has no overrides and the removed workspace is absent

#### Scenario: A workspace without overrides omits them

- **WHEN** a workspace has no stored overrides or has an empty override object
- **THEN** its JSON object has no `search` or `ocr` override key

#### Scenario: Rename keeps overrides

- **WHEN** a workspace with overrides is renamed
- **THEN** its new name keeps the same stored overrides and folder

#### Scenario: Remove drops overrides

- **WHEN** a workspace with overrides is removed
- **THEN** the entry and its overrides leave the list while its folder and
  index remain

#### Scenario: Add starts without overrides

- **WHEN** a workspace is added
- **THEN** it has no search or OCR override and inherits the global settings

#### Scenario: Workspace command has no override subcommand

- **WHEN** `idxr workspace` is asked for a subcommand other than `list`, `add`,
  `rename`, `remove`, or `use`
- **THEN** the status is 2 and the command is refused

### Requirement: A selected workspace uses its overrides

Selecting a workspace as active, selecting one for a run with `--workspace` or
`IDXR_WORKSPACE`, or choosing one on the terminal workspace screen SHALL use
that workspace's effective search and OCR settings. The terminal switch SHALL
apply them when the new corpus opens. Switching away from an overriding
workspace SHALL restore the stored global settings for a workspace without
overrides. A folder given for one run SHALL not use workspace overrides.

#### Scenario: Active workspace uses its settings

- **WHEN** `index`, `ask`, `watch`, or `doctor` runs with the active workspace
- **THEN** it uses that workspace's search and OCR overrides

#### Scenario: Named workspace uses its settings

- **WHEN** a run selects another workspace with `--workspace` or
  `IDXR_WORKSPACE`
- **THEN** it uses that workspace's overrides and leaves the active workspace
  unchanged

#### Scenario: Terminal switch applies settings

- **WHEN** a workspace is chosen on the terminal workspace screen
- **THEN** the opened corpus immediately uses that workspace's search and OCR
  overrides

#### Scenario: Switching away restores global settings

- **WHEN** the terminal switches from a workspace with overrides to one without
  overrides
- **THEN** the new workspace uses the stored global settings, not the previous
  workspace's overrides

#### Scenario: Folder-only run uses global settings

- **WHEN** `--folder`, `IDXR_FOLDER`, a positional folder for `index` or
  `watch`, or a terminal folder argument gives a folder for one run
- **THEN** the run uses global settings and no workspace override
