# Proposal

## Why

Every setting can only be changed through the setup screen, which needs a
terminal. A container, a scheduled job, or a cluster cannot configure the tool:
it has to be handed a file written somewhere else, and a mistake in that file
is found only when a command fails. The file also has no version, so a later
build cannot tell an old file from a new one or migrate it.

## What Changes

- The configuration file records a version. A file without one is migrated
  when it is read, a file written by a newer build is refused, and every
  write records the current version and keeps keys this build does not know.
- Effective settings are built from the defaults, then the file, then
  environment variables, then flags. The config command and the
  non-interactive commands use them; the terminal keeps the settings the
  setup screen saved.
- `idxr config`: prints the effective settings and validates them, as text or
  as one JSON document. Exit 0 when they are usable, 1 when they are not.
- `idxr config set`: writes the file from flags and environment over the
  current file, atomically with mode 0600, keeping unknown keys. It refuses an
  invalid result or a folder that cannot be used, and writes nothing then.
- A remote configuration written this way still needs the setup confirmation
  before anything is sent. `config set` says so and does not record it.
- The setup screen stays the guided first run and the only writer in the
  terminal. It now saves the current version.

## Capabilities

### New Capabilities

- `configuration`: the file and its version, migration, and preservation of
  unknown keys; the effective settings built from defaults, file,
  environment, and flags; the command that shows, validates, and writes the
  file; and the rule that none of this confirms data may leave the machine.

### Modified Capabilities

None. The setup screen, the index, and the commands keep their behavior. The
file gains a version, and the non-interactive commands also read the
environment overlay.

## Impact

- `internal/config`: the version and its migration, the overlay, and the
  validation helpers.
- `cmd/idxr`: the `config` command and its dispatch.
- `internal/session`: applies the environment overlay when it loads the file
  itself; the terminal passes its own settings and is unaffected.
- `internal/doctor`: applies the same overlay.
- README, help text, and the first-run guidance.
- No dependency, index, or configuration key is removed. An older build
  ignores the version key and still works.
