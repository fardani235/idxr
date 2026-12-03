# Proposal

## Why

When a run goes wrong, the tool reports one symptom at a time. A person cannot
see in one place whether `pdftotext` is installed, whether the model service
has the configured model, whether the index is damaged, or how much disk is
left. They run a command, read one error, and guess. Explaining a problem to
someone else means collecting that information by hand.

## What Changes

- A third non-interactive command, `idxr doctor`, that checks the machine and
  prints a report.
- Checks: the runtime and version, the configuration, the folder,
  `pdftotext`, the index (presence, schema, and integrity), free disk, the
  local model service, the chat model, and the embedding model.
- Each check carries one status: ok, warn, fail, or skip, with a detail and,
  when there is an action, a hint.
- A text report for a person and a versioned JSON document for a script.
- Exit 0 when no check fails, 1 when a required check fails, 2 on a usage
  error, and 128 plus the signal number when interrupted.
- It runs without a configuration: the missing configuration is itself a
  failed check, and the checks that need it are skipped.
- It is read-only. It does not create or change the index, the configuration,
  or any file in the indexed folder, and it sends no note text or question
  anywhere.

## Capabilities

### New Capabilities

- `diagnostics`: one command that reports whether this machine can index and
  answer, with a status per check, a human report, a machine-readable report,
  and an exit status.

### Modified Capabilities

None. The doctor command is new behavior. The existing commands and their
interfaces do not change.

## Impact

- `cmd/idxr` gains a `doctor` subcommand and its help.
- A new package holds the checks, with the probes injected so a test needs no
  model service, no keyring, and no fixed disk.
- `internal/index` gains an integrity check on the store.
- A small disk-space probe with a platform fallback.
- The README gains a section. The Makefile is unchanged.
