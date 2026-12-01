# Proposal

## Why

This repository has no `.gitignore` and no commits yet. The first `git add .`
would therefore pick up build output, coverage reports, and the local index and
scratch files that `idxr` writes during development. Once such a file is in
history, removing it needs a rewrite, so the ignore rules must exist before the
first commit.

## What Changes

- Add one root `.gitignore` for the `idxr` Go application.
- Ignore compiled binaries and build directories, test and coverage output, and
  profiling output produced by `go build`, `go test`, and `go tool pprof`.
- Ignore local runtime state written when the tool is run from a checkout: the
  SQLite index and its write-ahead log, scratch folders, and local environment
  files holding backend choices or credentials.
- Ignore operating system and editor files that are not project content.
- Keep tracked: `go.mod`, `go.sum`, all source, `testdata` fixtures including the
  fixture PDFs, `openspec/` artifacts, and `README.md`.
- Document the rule set and its rationale in `design.md` so later changes do not
  silently re-ignore a fixture or a generated file that must be committed.
- **No** change to any runtime behavior, source file, or dependency.

## Capabilities

### New Capabilities

None. Repository ignore rules are project tooling. They change no behavior the
application exhibits at run time, so this change sets `skip_specs: true` in
`.openspec.yaml` rather than inventing a requirement.

### Modified Capabilities

None.

## Impact

- One new file at the repository root: `.gitignore`.
- No code, API, dependency, or data format changes.
- Every future `git add` and `git status` in this repository is affected, and the
  first commit is the deadline for the rules to be correct.
