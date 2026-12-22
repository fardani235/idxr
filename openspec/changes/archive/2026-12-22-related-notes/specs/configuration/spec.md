# Spec Delta

## MODIFIED Requirements

### Requirement: Effective settings

The config command and non-interactive commands SHALL build settings from
defaults, the file, environment variables, and flags. The file layer SHALL
include selected workspace overrides after global values. `IDXR_WORKSPACE` or
`--workspace` SHALL select a workspace's folder; `IDXR_FOLDER` or `--folder`
is used for the run, not written, except `contents` and `related`, which use
the workspace folder, refuse `--folder`, and ignore `IDXR_FOLDER`. Showing or
validating them SHALL NOT write the file.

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

#### Scenario: The related command uses the workspace

- **WHEN** `idxr related` runs with `IDXR_FOLDER` set and no `--workspace`
- **THEN** the selected workspace's index is queried, its effective floor is
  used, and the folder variable is ignored

#### Scenario: Showing changes nothing

- **WHEN** the settings are shown
- **THEN** the file's content and modification time are unchanged
