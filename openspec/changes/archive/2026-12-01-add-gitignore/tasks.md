# Tasks

## 1. Author the ignore file

- [x] 1.1 Create `.gitignore` at the repository root with the four sections and
  the exact rules recorded in `design.md` (binaries and release output; test,
  coverage, and profiling output; local runtime state; local credentials;
  operating system and editor files). Verify that `git check-ignore -v` returns a
  matching rule, with its line number, for `idxr`, `bin/idxr`, `dist/idxr-linux-amd64`,
  `coverage.out`, `cmd/idxr/coverage.out`, `cpu.prof`, `index.sqlite`,
  `index.sqlite-wal`, `data/chunks.bin`, `.env`, `.env.local`, `secret.key`,
  `.vscode/settings.json`, and `.DS_Store`.
- [x] 1.2 Add the two explanatory comments the design requires: one line stating
  that the leading `/` anchors a rule to the repository root so `testdata`
  fixtures stay tracked, and one line stating how to keep a shared editor file
  (`git add -f .vscode/launch.json`). Verify with
  `grep -n 'anchored\|git add -f' .gitignore` that both lines are present, and
  that no rule targets `vendor/`, `openspec/`, `testdata/`, `go.sum`, or
  `*.pdf`.

## 2. Verify the rules against a simulated checkout

- [x] 2.1 Assert the ignored column of the matrix in `design.md`. Verify by
  running a loop that calls `git check-ignore -q -- <path>` for every ignored
  row and fails with a non-zero exit when any row is not ignored; record the
  command output in the change review notes.
- [x] 2.2 Assert the tracked column, which is the part a wrong rule breaks
  silently. Verify that `git check-ignore -q --` exits 1 (no match) for
  `go.mod`, `go.sum`, `cmd/idxr/main.go`, `README.md`, `.gitignore`,
  `testdata/paper.pdf`, `testdata/golden.out`, `testdata/expected.golden`,
  `internal/index/index.sqlite`, `internal/llm/testdata/server.key`,
  `internal/llm/testdata/.env`, and `openspec/specs`.
- [x] 2.3 Re-run the matrix in a scratch copy of the repository after creating
  the artifacts the rules target (`idxr`, `bin/idxr`, `dist/idxr-linux-amd64`,
  `coverage.out`, a root `index.sqlite` with its `-wal` sibling, `data/`, and a
  root `.env`). Verify that `git status --short` lists none of them, that
  `git status --ignored --short` lists all of them with `!!`, and that the real
  checkout is left unchanged.

## Workflow follow-up

- Apply the change before the first source commit, because the file must exist
  before anything is committed.
- Archive the change after review and after the tasks above are complete.
- Verify the archived result matches `.gitignore` in the repository root.
