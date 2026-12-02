# Proposal

## Why

The tool can only be used through its terminal interface. The answer pipeline
is now a reusable service, but there is still no way to index a folder or ask a
question from a script, a cron job, an editor, or a container. Every run needs
a person and a terminal, so the tool cannot be automated or tested without one.

## What Changes

- Two non-interactive commands: `idxr index [folder]` and `idxr ask [question]`.
  They use the same configuration, index, search, and answer pipeline as the
  interactive interface.
- `ask` reads the question from standard input when no argument is given, so it
  works in a pipe.
- `--json` on both commands, with one versioned document on standard output for
  scripts.
- A defined exit status: success, failure, usage error, no passage, and
  interruption.
- Progress, warnings, and errors go to standard error, so standard output can
  be redirected or piped.
- The shared setup (configuration, folder checks, index open, model clients,
  and the egress rule) moves out of the terminal package into one place that
  both entry points use. The interactive interface keeps its behavior.
- The interactive default, the folder argument, `--setup`, `--version`, and
  `--render-check` stay as they are.

## Capabilities

### New Capabilities

- `headless-commands`: non-interactive indexing and asking, their output and
  exit status, the separation of standard output from progress, and the safety
  rules that also apply without a terminal.

### Modified Capabilities

None. The interactive interface and the indexing behavior do not change; this
change adds an entry point to them.

## Impact

- A new shared package for the setup both entry points need. `internal/tui`
  uses it instead of its own copy.
- `cmd/idxr` gains subcommands and flags.
- One new capability specification. The indexing and chat requirements keep
  their text.
- No dependency, configuration schema, or index schema change. `internal/ask`
  is reused as it is.
- The README gains a section on non-interactive use.
