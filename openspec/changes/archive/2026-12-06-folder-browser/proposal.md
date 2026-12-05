# Proposal

## Why

Choosing the indexed folder means typing an absolute path into a text field.
The path is long and easy to get wrong, and paths that matter are often hidden
under the home directory (`~/.local/share/idxr/mail/...`). A directory picker
inside the setup screen removes the typing without changing what the folder
means or when it is saved.

## What Changes

- The setup screen's folder row gains a directory browser, opened with
  `ctrl+o`.
- The browser lists the directories of the current folder, starting at the
  value already in the field.
- `enter` enters a directory; `enter` on **Use this folder** writes the
  current directory into the folder field and closes the browser.
- `esc` closes the browser and keeps the typed value. It does not leave the
  setup screen.
- Hidden directories are shown, because the folders this change is meant to
  serve live under hidden paths. The indexer still skips hidden entries
  inside the chosen folder.
- The existing folder checks are unchanged: the chosen path must exist, be a
  directory, and not hold idxr's cache or configuration.
- The folder is still saved to the configuration when the user confirms the
  setup screen. Only the way it is entered changes.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `cited-chat`: the setup screen can choose the folder with a directory
  browser, in addition to typing it.

## Impact

- `internal/tui/setup.go`: the folder row and its key handling.
- A new `internal/tui/browse.go` for the browser panel.
- `internal/tui/setup_test.go` and the TUI harness tests.
- No change to the index schema, the walker, the configuration format, the
  headless commands, or the folder rules.
