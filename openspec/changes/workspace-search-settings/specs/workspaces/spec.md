# Spec Delta

## ADDED Requirements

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

## MODIFIED Requirements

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

### Requirement: A workspace and a folder are not mixed by a run

`index`, `ask`, `doctor`, `contents`, and `watch` SHALL refuse `--workspace`
together with a folder, as `--folder` or, for `index` and `watch`, as the only
argument, with a usage error (2). `contents` SHALL refuse a folder even when no
workspace is named. `config` SHALL accept both and show the folder for that run;
`config set` SHALL accept both and write the folder into the named workspace.

#### Scenario: A workspace and a folder are given

- **WHEN** `--workspace` and a folder are given to `index`, `ask`, `doctor`,
  `contents`, or `watch`
- **THEN** the status is 2 and nothing runs

#### Scenario: Contents refuses a folder

- **WHEN** `contents --folder notes` runs without `--workspace`
- **THEN** the status is 2 and no tree is printed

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
