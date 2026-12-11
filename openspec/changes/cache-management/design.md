# Design

## Context

See `proposal.md` for the motivation. The cache is the user cache directory
(`index.CacheBase`), `~/.cache/idxr` on Linux. Each index lives in a directory
named by the first 16 bytes of the SHA-256 of the resolved folder path
(`index.Location`), as 32 lowercase hex characters, and holds `index.sqlite`,
`index.sqlite-wal`, `index.sqlite-shm`, `open.lock`, and `write.lock`. There is
no separate vector file: the approximate index is stored in `index.sqlite`.
The index records its folder under the meta key `root_path`.

`index.OpenReadOnly` refuses an index of another schema version and an index
with a pending write-ahead log. That is right for a search, but the cache
command must still name the folder. `internal/index` opens the lock files with
a blocking lock; `internal/web` has a non-blocking try for the same purpose.
The command environment carries the cache base. The README's only cache advice
is to delete the whole cache directory and the configuration.

## Goals / Non-Goals

**Goals:**

- List, size, and remove one entry without a configuration, a model, or a
  search open.
- The list names the recorded folder when it can be read, the size, the last
  use, and the lock state.
- The id removes an entry whose folder cannot be read.
- Removal touches only the entry directory.

**Non-Goals:**

- Eviction, a cache size limit, or automatic removal.
- Moving or rebuilding an index.
- A workspace manager or a new index location.
- Deleting the configuration.

## Decisions

### An entry is a 32-hex directory

The list enumerates the cache base's directories whose name is 32 lowercase hex
characters. That is the id. The directory may hold no index, a damaged one, an
older schema, or a pending journal; it is still an entry, because it takes disk
and may need removal. A stray file or a differently named directory is not an
entry.

The recorded folder is read with a plain read-only SQLite query on
`index.sqlite` for the `root_path` meta row, without the schema-version gate
and without `trusted_schema` functions. A missing meta table, a damaged file, a
locked file, or a readable index that never recorded a folder gives an unknown
folder and an empty value; the id still names the entry. A journal that is
pending can make the query fail; the folder is then unknown, and a `cache list`
during a write may show it so.

### The size and the last use

The size is the sum of the regular files under the directory, found by a walk
that does not follow symbolic links; a link counts as its own length. Hard
links are counted by name, so the value is an upper bound on the reclaimable
space. The real files are `index.sqlite`, its write-ahead log and shared-memory
file, and the two lock files.

The last use is the newest modification time among the files, excluding
`open.lock` and `write.lock`. A read-only question can update the log and the
shared-memory file, so the value is the last use as well as the last write; the
field is `last_use`, and the report says "last use".

### Held means a lock is held

The removal probes `write.lock` and `open.lock` without blocking, through
`os.Root` and without `O_CREATE`: a missing lock file means not held, and the
probe creates nothing. A run holds an index while it opens or writes it. A
session that keeps an index open after opening holds no lock; the command does
not detect it. On Linux the open index keeps working from the unlinked file; on
Windows the removal fails. The proposal and the spec state this limit.

### Removal by folder or by id

The removal first `Lstat`s the candidate id through the cache root. A missing
entry, a file, or a link is refused with status 1; only a directory is
removed. An id is exactly 32 lowercase hex characters. A folder argument is
resolved the way the index was: `index.ResolveRoot` when the folder exists,
otherwise the cleaned absolute path. A folder path that is itself 32 hex is
treated as a folder when that folder exists, and as an id otherwise.

The recorded folder is compared with the resolved folder only when the index is
readable; a mismatch is refused. A damaged index is removed by its id, where no
comparison is possible. The cache base is opened with `os.Root` and the removal
is `Root.RemoveAll(id)`, so a crafted id cannot leave the cache. The folder,
the notes, and the configuration are never touched.

### The commands and the document

`cache list`, `cache size`, and `cache remove <folder-or-id>`, each with a flag
set that holds only `--json`; any other flag is a usage error. The command is
dispatched as `cache` and given as `./cache` when a folder has that name. It
needs no configuration and uses the cache base from the environment. It opens
no model and no search index.

The exit status is 0 on success, 1 when an entry is held or absent or the cache
directory cannot be used, and 2 on a usage error. The summary goes to standard
output; problems go to standard error as one line.

The JSON document uses `version`, `command` (`cache`), `action` (`list`,
`size`, or `remove`), `ok`, `caches`, and `error`. `caches` holds the entries
for `list`, and the entries it summed for `size`, with `id`, `folder` (empty
when unknown), `size` in bytes, `last_use` as RFC 3339 (empty when unknown),
and `held`. `size` adds top-level `total` and `count`; `remove` adds top-level
`removed` as the id. A usage error with `--json` still writes a document with
`ok` false.

### A missing or read-only cache

A missing cache directory makes `list` and `size` report no entries and exit 0;
`remove` exits 1 and names the cause. A read-only cache directory lets `list`
and `size` work, because the probe creates no file; `remove` exits 1.

### Tests

A temporary cache base holds a normal index, an older-schema index, an index
with a pending log, a damaged index, an empty hash directory, a 32-hex regular
file, and a symbolic link. The tests check the list, the folder read, the size
(the log and shared-memory files, a link, a hard link), the last use, the JSON,
the removal by folder and by id, a missing id, a 32-hex file, the refusal while
a writer holds the lock, an open-idle index, a folder that is gone, a read-only
cache, a missing cache, and a `cache list` while a writer runs. A command test
runs with no configuration.

## Risks / Trade-offs

- **An open but idle session is not detected.** → The spec states it; the lock
  is the only record the command can see.
- **The last use is approximate.** → A read-only question can update the log
  and shared-memory file; the field says "last use".
- **A damaged or empty entry has no folder.** → The id is the removal path.
- **Hard links count twice.** → The size is an upper bound.
- **A list during a write may show no folder.** → The id is still present; the
  name returns after the write.
