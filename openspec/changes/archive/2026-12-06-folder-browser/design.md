# Design

## Context

See `proposal.md` for the motivation.

The setup screen is a form (`internal/tui/setup.go`). Its rows are a folder
text field, chat and search choices, an optional model row, optional remote
fields, and a confirm button. Keys are handled in `setupModel.update`; the
screen is routed from `App.updateSetup`. An `esc` on the setup screen returns
to the chat when one is configured.

The folder is resolved by `index.ResolveRoot` and checked by
`session.CheckFolder`. The second refuses a folder that holds idxr's cache or
configuration directory. The index is keyed by the resolved folder, so the
chosen value must be the same kind of absolute path the field already
produces.

The terminal is at least 40 columns wide; the setup screen already renders at
80 columns in tests.

## Goals / Non-Goals

**Goals:**

- Choose a directory with keys, without typing a path.
- Reach hidden directories, because the mail cache lives under
  `~/.local/share/idxr/mail/...`.
- Leave the folder field, the save rule, and the folder checks unchanged.

**Non-Goals:**

- No recent-folder list and no switching between corpora during a chat.
- No new configuration key and no change to the headless commands.
- No file selection: only directories can be chosen.
- No new rule about which directories are indexable; `session.CheckFolder`
  stays the only check.

## Decisions

### A modal panel over the setup screen

The browser is a panel, not a screen. The setup form stays visible behind it.
While the panel is open, every key goes to the panel; the setup form receives
none. `esc` closes the panel first; the setup screen's own `esc` runs only
when the panel is closed. This keeps the form state and the folder draft in
place.

Alternative: a separate setup screen for browsing. Rejected: it duplicates
the form and needs a return path.

### `ctrl+o` on the folder row

Opening the browser needs a key that does not conflict with text editing or
the form's `up`/`down`/`enter`/`esc`. `ctrl+o` is free in the setup screen and
in the chat. The folder row's hint says so, and the footer gains it.

Alternative: `enter` on the folder row opens the browser. Rejected: it breaks
the type-then-enter flow, and `enter` already moves to the next row.

### A "Use this folder" row

The list starts with **Use this folder**, then `..` when the current
directory is not the root, then the subdirectories. `enter` on **Use this
folder** puts the current directory into the field and closes the panel, or
keeps the panel open and says why when the field cannot hold the path (see
below). This makes the choose action visible and keeps `enter` meaning "go
in" everywhere else.

Alternative: a separate key to choose. Rejected: one more key to learn for a
choice that is already on screen.

### Show hidden directories

The browser lists every directory, including names that start with a dot,
dimmed. The indexer's hidden rule concerns entries inside the indexed folder,
not the folder itself, so this introduces no inconsistency: choosing
`~/.local/share/idxr/mail` is valid today.

Alternative: hide dot directories by default and add a toggle. Rejected: the
main reason for the feature is a hidden path, and a hidden default would make
the browser look broken for that path.

### Resolve a chosen symlink once

`index.ResolveRoot` already evaluates symlinks and returns the real path.
When the browser enters a directory that is a symlink, it sets the current
path to the resolved directory, so a link back to a parent cannot loop. The
folder field receives the resolved path, as it would after typing one.

### Start at the current value

The browser starts at the folder currently in the field, expanded and
resolved when possible. If the value is empty or cannot be resolved, it
starts at its nearest existing parent, then the home directory, then the
filesystem root. The nearest parent is what a user typing a partial path
expects; the home directory is the fallback when nothing above the value
exists.

### Unreadable entries are skipped; unreadable directories are reported

Listing skips an entry it cannot stat. Entering a directory that cannot be
read keeps the current directory and shows the reason in the panel. The form
is not affected.

### A path the field cannot hold is refused

The folder field is a text input whose sanitizer drops some control
characters. On choosing, the app compares the field's value with the chosen
path. When they differ, it restores the previous value, keeps the panel open,
and says the name cannot be shown. Writing the sanitized path instead could
open a different folder that happens to have that name.

### Layout at 80 columns

The panel header is the current directory, shortened from the left (for
example `…/idxr/mail/alice`), so the last segments stay visible. Entry names
are clipped at the right. The list is one column; `pgup` and `pgdn` move by a
page, and the selected entry stays visible. A long list scrolls with an
offset, not by growing the panel past the terminal height.

### Tests through the existing harness

The TUI harness already drives keys and captures the screen. The browser
tests use a temporary directory tree, press `ctrl+o`, move, enter, and
choose, then assert the folder field and the panel content. The golden
screens are not needed for every case; the harness can assert text.

## Risks / Trade-offs

- **A new filesystem surface in the TUI.** The setup screen already stats and
  validates arbitrary paths, so the browser adds directory listing, not a new
  privilege. It lists only directories and never writes.
- **Long lists.** A directory with thousands of entries scrolls but has no
  incremental search in this change. The field still accepts typing, so a
  known path is not blocked.
- **No "new folder" action.** A user who needs a folder that does not exist
  still creates it outside idxr and then chooses it. Creating directories
  inside the picker would add a write path that the tool does not have today.
