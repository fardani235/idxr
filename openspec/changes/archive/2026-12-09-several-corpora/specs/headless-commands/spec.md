# Spec Delta

## MODIFIED Requirements

### Requirement: Index command

The `index` command SHALL update the index for the selected workspace's
folder, or for a folder named for one run by `--folder`, `IDXR_FOLDER`, or the
only argument. `--workspace` or `IDXR_WORKSPACE` selects the workspace; the
active one is the default. It SHALL print a summary with the file, passage,
read, unchanged, and removed counts and the problem count, and SHALL list each
file with a problem on standard error with its reason.

#### Scenario: Summary and problems

- **WHEN** a folder holds two notes and one PDF without a text layer
- **THEN** the summary reports the two notes, lists the PDF with its reason on
  standard error, and the status is 0
#### Scenario: Second run is incremental

- **WHEN** the command runs twice with no file change between the runs
- **THEN** the second summary reports both files as unchanged

#### Scenario: Folder override is not saved

- **WHEN** `--folder` names another folder
- **THEN** that folder is indexed and the configuration file is unchanged

#### Scenario: A workspace is selected

- **WHEN** `--workspace` names a workspace
- **THEN** that workspace's folder is indexed and the configuration file is
  unchanged
