# Tasks

## 1. The cache reader

- [ ] 1.1 Add a cache reader under `internal/index` (or a small `internal/cache` package) that enumerates the cache base's 32-hex directories, reads `root_path` with a plain read-only query (no schema-version gate), and returns the id, the folder or "", and the directory. Verify with tests for a normal index, an older-schema index, a pending journal, a damaged index, an empty hash directory, and a non-hash directory that is not listed.
- [ ] 1.2 Add the size walk (regular files, no link following, links by their own length, hard links counted by name) and the last use (the newest file time, excluding the two lock files). Verify with tests for `-wal` and `-shm`, a symbolic link, a hard link, and an entry with no readable file.

## 2. The lock probe

- [ ] 2.1 Add a non-blocking lock probe to `internal/index` that opens through `os.Root` without `O_CREATE`, treats a missing lock file as not held, and never creates a file. Verify a held writer is detected, an idle index is not, a read-only cache is probed, and the cache is unchanged after a probe.
- [ ] 2.2 Use the probe in the cache reader. Verify an entry reports `held` for a held writer and not for a closed or idle index.

## 3. The list and size commands

- [ ] 3.1 Add `cmd/idxr/cache.go` with `cache list` and `cache size`, a flag set that holds only `--json`, the dispatch in `cmd/idxr/headless.go`, the `./cache` folder rule, and the help text. Verify `cache` runs with no configuration, opens no model or search index, and refuses any other flag as a usage error.
- [ ] 3.2 Implement the text and JSON forms for `list` and `size`: the entries with id, folder, size, last use, and held; the top-level `total` and `count`. Verify the JSON keys, the statuses, and that a usage error with `--json` still writes a document.

## 4. The remove command

- [ ] 4.1 Resolve the argument: an existing folder path wins, otherwise 32 lowercase hex is an id. `Lstat` the entry through the cache root and refuse a missing id, a regular file, or a link with status 1. Verify both forms and the refusals.
- [ ] 4.2 Compare the recorded folder with the resolved folder when the index is readable, and refuse a mismatch. Remove with `os.Root` and `Root.RemoveAll`; verify the notes folder and the configuration are unchanged, a link is not followed, and a damaged index is removed by id.
- [ ] 4.3 Refuse an entry whose `write.lock` or `open.lock` is held, with the reason and status 1; record the open-idle session as a known limit in the test. Verify the held case, the open-idle case, an argument with no entry, and a folder that is gone.
- [ ] 4.4 Handle a missing cache directory (`remove` exits 1 and names the cause) and a read-only cache directory (status 1). Verify both.
- [ ] 4.5 Implement the remove JSON document with top-level `removed` and the shared keys. Verify the document on success and on a refusal.

## 5. Documentation

- [ ] 5.1 Add the cache section to the README: the three commands, the entry fields, the id for a damaged index, the open-idle limit, and the unchanged full-reset advice. Verify the commands run as written.
- [ ] 5.2 Add `cache` to the command list and the help, and remove the implied `--workspace`/`--folder` from the cache entry. Verify `idxr cache --help`, `idxr cache list --help`, and the help tests pass.

## 6. Integration checks

- [ ] 6.1 Run `gofmt -l cmd internal`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/index ./cmd/idxr`. Verify all pass.
- [ ] 6.2 Run `openspec validate cache-management --strict`, `openspec validate --all --strict`, and `openspec validate --archived --strict`. Verify all pass.

## Workflow follow-up

- Review the change before implementation.
- Apply the change, then archive it after review and verification.
