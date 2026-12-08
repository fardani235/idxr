# Proposal

## Why

idxr indexes one folder, and that folder is the only one the tool knows. A
person who keeps separate knowledge bases, such as personal notes, a work
folder, and a project, must edit the configuration file to change corpus, and
then the previous folder is no longer reachable from the tool.

The backlog item W3.17 asks for several named corpora that a person can keep
and switch between without editing the configuration file.

## What Changes

- The configuration holds an ordered list of named workspaces, each a name and
  an absolute folder, plus the active workspace. **BREAKING** for the file
  format: a version 1 file becomes version 2, and an older build refuses it.
  A version 1 file is migrated to one workspace named `default` for its folder.
- The index stays keyed by the folder path, as it is today. A workspace is a
  name for a folder, so the upgrade changes nothing in the cache, and a build
  before or after this change reads the same index.
- `idxr workspace list|add|rename|remove|use` manages the list without a
  terminal, with a JSON form. Removing a workspace never deletes its folder or
  its index.
- `--workspace NAME` and `IDXR_WORKSPACE` select a workspace for `index`,
  `ask`, `doctor`, and `config`, and are not saved. `--folder`, the positional
  folder, and `IDXR_FOLDER` keep their current meaning: a one-run corpus that
  is not saved.
- The terminal interface gains a workspace screen on `ctrl+g`: select, add,
  rename, and remove. Selecting one saves it as active and opens the corpus.
- Model, search, tokenizer, and mail settings stay global: one set for every
  workspace. The mail folder may not overlap any workspace's folder.

## Capabilities

### New Capabilities

- `workspaces`: the workspace command, how every entry point selects one, the
  one-run folder rule, and the terminal switcher.

### Modified Capabilities

- `configuration`: the file version moves to 2 with a migration from the single
  folder; the configuration holds the named list; the config command shows the
  list and the selected workspace; the config set command writes a workspace;
  effective settings gain the workspace selection; the mail overlap check
  covers every workspace.
- `headless-commands`: the index command takes its folder from a workspace as
  well as from the folder override.
- `diagnostics`: the report names the examined workspace and separates a
  missing selected folder from a missing unselected one.

## Impact

- `internal/config`: schema, version 2, migration, workspace validation, and
  the effective-settings overlay.
- `cmd/idxr`: the `workspace` command, `--workspace`, the config document, the
  mail overlap check, and `--workspace` on `index`, `ask`, and `doctor`.
- `internal/session`: selecting the workspace and the folder for a run.
- `internal/tui`: the workspace screen and key, the setup screen, the folder
  argument, and the switch that stops a question and clears the transcript.
- `internal/doctor`: the selected workspace's folder, and the report naming it.
- Tests in these packages, the README, the help text, and the version fixtures.
  No new dependency, and `internal/index` is unchanged.
