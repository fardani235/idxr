# Design

## Context

See `proposal.md` for motivation.

Current state, observed on 2026-12-01:

- The repository root holds only `.git/` and `openspec/`. The `master` branch has
  no commits, and `git status` reports `openspec/` as untracked.
- No `.gitignore` exists at any depth.
- The application described by `openspec/changes/local-notes-chat` is not written
  yet. Its planned layout is `cmd/idxr`, `internal/{extract,chunk,index,search,llm,tui}`,
  `go.mod`, `go.sum`, `testdata` fixtures (including a PDF), golden files, and
  `README.md`.
- That design writes its index and configuration outside the checkout:
  `$XDG_CACHE_HOME/idxr/<path-hash>/` and `$XDG_CONFIG_HOME/idxr/`. A repository
  ignore file is therefore a safety net for development runs, not the tool's
  primary storage location.

Two constraints follow from the planned layout. First, fixtures and golden files
must stay tracked, so broad extension rules such as `*.pdf`, `*.out`, and `*.db`
are unsafe. Second, the rules must be in place before the first commit, because
removing an ignored-by-mistake file from history needs a rewrite.

## Goals / Non-Goals

**Goals:**

- One root `.gitignore` that covers every artifact `go build`, `go test`, and
  `go tool pprof` produce by convention.
- Cover local run state (index file, write-ahead log, scratch folder, local
  environment file) without hiding anything under `testdata/`.
- Keep the file small enough that a reviewer reads all of it.
- Prove the result with `git check-ignore` rather than assuming it.

**Non-Goals:**

- No `.gitattributes` (line endings, binary diff, linguist rules). Separate
  concern, separate change.
- No ignore rules for a frontend toolchain. The application has no JavaScript
  build.
- No global or per-user ignore file, and no per-directory `.gitignore` files.
- No decision about vendoring `vendor/`; if the project vendors later, that
  directory must be committed and this file must not hide it.
- No ignore rule for `openspec/`, `go.mod`, `go.sum`, `README.md`, or any source.

## Decisions

### One root file, patterns anchored with `/` where the path is known

A single `.gitignore` at the repository root, with a leading `/` on every rule
whose target is a known repository-level path (`/idxr`, `/bin/`, `/dist/`,
`/data/`, `/*.sqlite`, `/.env`, `/*.key`). The leading slash is what keeps a
fixture in `internal/llm/testdata/server.key` or `internal/index/index.sqlite`
visible while the root-level development artifact is ignored.

Alternatives considered: per-directory `.gitignore` files (more precise but more
files to keep in sync), and an unanchored `*.sqlite` (simple but hides fixtures).

### Ignore the conventional build, coverage, and profiling names

Rules: `/idxr`, `/idxr.exe`, `/bin/`, `/dist/`, `*.test`, `*.prof`,
`coverage.out`, `*.coverprofile`, `coverage.html`, `/*.out`, `cpu.out`, `mem.out`.

`coverage.out` is unanchored because `go test -coverprofile` in a package
directory writes there. `/*.out` is root-only so a golden file such as
`testdata/golden.out` stays tracked. `*.out` as a blanket rule was rejected for
exactly that reason, and a golden file named `expected.out` under `testdata/`
would have been silently dropped.

### Runtime state and credentials are root-scoped

Rules: `/*.sqlite`, `/*.sqlite-wal`, `/*.sqlite-shm`, `/*.sqlite3`, `/*.db`,
`/*.db-wal`, `/*.db-shm`, `/data/`, `/.idxr/`, `/.env`, `/.env.*`, `/*.key`.

The index normally lives in the user cache directory, so these rules only catch
an accidental run that points state at the checkout. The `-wal` and `-shm`
siblings are listed explicitly; SQLite creates them next to the database file.
`/.idxr/` and `/data/` are the two folder names a developer is likely to choose
for a local corpus or a scratch index.

### System and editor files, with `.vscode/` documented

Rules: `.DS_Store`, `Thumbs.db`, `.idea/`, `.vscode/`, `*.swp`, `*.swo`, `*~`.

`.vscode/` is ignored as a whole directory, which is the common Go choice. The
cost is that a shared `launch.json` must be force-added with
`git add -f .vscode/launch.json`. This is stated in the file itself as a comment
so nobody rediscovers it.

### Verification with `git check-ignore`, not inspection

The rules are checked against a two-column matrix: paths that must be ignored,
and paths that must stay tracked. Each row is asserted with
`git check-ignore -q -- <path>` and its negation. The tracked column is the
important one, because a wrong ignore rule fails silently.

A scratch repository under `/tmp` was used to validate the rules on 2026-12-01.
The verified matrix:

| Path | Expected |
| --- | --- |
| `idxr`, `idxr.exe`, `bin/idxr`, `dist/idxr-linux-amd64` | ignored |
| `coverage.out`, `cmd/idxr/coverage.out`, `cover.coverprofile`, `coverage.html` | ignored |
| `cpu.prof`, `cpu.out`, `mem.out`, `internal/index/index.test` | ignored |
| `index.sqlite`, `index.sqlite-wal`, `index.db`, `index.db-shm` (root) | ignored |
| `data/chunks.bin`, `.env`, `.env.local`, `secret.key`, `.vscode/settings.json` | ignored |
| `.DS_Store`, `notes.md~` | ignored |
| `go.mod`, `go.sum`, `cmd/idxr/main.go`, `README.md`, `.gitignore` | tracked |
| `testdata/paper.pdf`, `testdata/golden.out`, `testdata/expected.golden` | tracked |
| `internal/index/index.sqlite`, `internal/llm/testdata/server.key`, `internal/llm/testdata/.env` | tracked |
| `openspec/specs` | tracked |

### Final rule set

```gitignore
# Binaries and release output
/idxr
/idxr.exe
/bin/
/dist/

# Test, coverage, and profiling output
*.test
*.prof
coverage.out
*.coverprofile
coverage.html
/*.out
cpu.out
mem.out

# Local runtime state written when running from a checkout
/*.sqlite
/*.sqlite-wal
/*.sqlite-shm
/*.sqlite3
/*.db
/*.db-wal
/*.db-shm
/data/
/.idxr/

# Local credentials
/.env
/.env.*
/*.key

# Operating system and editor files
.DS_Store
Thumbs.db
.idea/
.vscode/
*.swp
*.swo
*~
```

## Risks / Trade-offs

- **A broad rule hides a fixture** → every state and credential rule is anchored
  to the root, and the tracked column of the matrix is asserted, not eyeballed.
- **A needed artifact slips in** → the first commit is reviewed with
  `git status --ignored -s`, which lists ignored files rather than hiding them.
- **`.vscode/` whole-directory ignore loses a shared setting** → documented in
  the file; force-add the one file.
- **`/data/` hides a real source folder** → the path is root-only and the
  planned layout puts all code under `cmd/` and `internal/`; the rule is
  removed if a root `data/` ever becomes source.
- **Rules drift from the code** → any future change that adds a build output
  must update this file; the check is the first-commit review, repeated whenever
  a new toolchain enters the repository.

## Migration Plan

1. Add `.gitignore` at the repository root before the first commit.
2. Run the matrix check and `git status --ignored -s`; confirm no tracked file
   matches an ignore rule (`git ls-files` is empty today, so this is a static
   check).
3. Commit the file together with, or before, the first source commit.

Rollback: delete the file. If an artifact was already committed, remove it from
the index with `git rm --cached <path>`; history rewriting is out of scope.

## Open Questions

None. Whether to add `.gitattributes` for line endings and binary fixtures can
be decided in a later change without altering this one.
