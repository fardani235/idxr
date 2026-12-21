# Spec Delta

## MODIFIED Requirements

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
