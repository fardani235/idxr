# Spec Delta

## MODIFIED Requirements

### Requirement: Effective settings

The config command and the non-interactive commands SHALL build their settings
from the defaults, then the file, then environment variables, then flags. A
workspace named by `IDXR_WORKSPACE` or `--workspace` SHALL select its folder; a
folder named by `IDXR_FOLDER` or `--folder` SHALL be used for the run and not
written by it, except `contents`, which uses the workspace's folder, refuses
`--folder`, and ignores `IDXR_FOLDER`. Showing or validating the settings SHALL
NOT write the file.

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

#### Scenario: The contents command uses the workspace

- **WHEN** `idxr contents` runs with `IDXR_FOLDER` set and no `--workspace`
- **THEN** the selected workspace's index is printed and the folder variable is
  ignored

#### Scenario: Showing changes nothing

- **WHEN** the settings are shown
- **THEN** the file's content and modification time are unchanged
