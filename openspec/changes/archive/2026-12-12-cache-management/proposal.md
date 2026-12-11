# Proposal

## Why

idxr keeps one index per indexed folder in the user cache directory, in a
directory named by a hash. There is no way to see which folders have an index,
how much disk each takes, when it last changed, or to remove one index
without deleting every index and the configuration. On this machine the cache
holds 11 indexes and 238 MB, one of them 197 MB, and the README's only advice
for a full reset is to delete the whole cache directory.

The index already records the folder it belongs to, the index directory and
its lock files exist, and a size walk is cheap. The missing piece is a command.

## What Changes

- Add `idxr cache list`, `idxr cache size`, and `idxr cache remove <folder-or-id>`,
  each with `--json`.
- `cache list` reports, for every 32-hex directory in the cache, the folder it
  was built from when that is readable, its size, when it last changed, and
  whether a run holds it. A directory whose folder cannot be read still has an
  id a person can remove.
- `cache size` reports the total size and the number of entries.
- `cache remove` removes one index directory and nothing else. It refuses an
  index a run holds, a missing entry, and an entry that is not a directory. It
  does not touch the folder, its notes, or the configuration.
- The cache commands use the cache directory and no configuration; they are
  exempt from the "read the configuration" rule and from the folder rules,
  because they name an index, not a corpus.
- The existing advice for a full reset stays; this command removes one index,
  not the whole cache.

## Capabilities

### New Capabilities

- `cache-management`: the cache commands, what an entry reports, the size, the
  removal, the lock check, and the document.

### Modified Capabilities

- `headless-commands`: `cache` joins the non-interactive entry points; it needs
  no configuration and is exempt from the folder rules; its summary goes to
  standard output.
- `configuration`: the "Effective settings" rule is exempt for `cache`, which
  reads no settings.

## Impact

- `cmd/idxr/cache.go`, the dispatch, the help, and the folder rule for a
  directory named `cache`.
- `internal/index`: a way to enumerate the cache directories, read the recorded
  folder without the schema-version gate, walk the size and the last change, and
  test a lock without writing. The lock is re-checked after it is taken, and a
  cache removal holds the locks while it renames and deletes the entry; that
  touches `internal/index/lock_flock.go` and `store.go`.
- The README's cache section, the command list, and the help.
- No new dependency. The index files are read as they are; a damaged, empty, or
  older-schema index is reported and can still be removed.
