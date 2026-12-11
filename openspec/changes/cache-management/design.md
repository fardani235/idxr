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

### The size and the last change

The size is the sum of the regular files under the directory, found by a walk
that does not follow symbolic links; a link counts as its own length. Hard
links are counted by name, so the value is an upper bound on the reclaimable
space. The real files are `index.sqlite`, its write-ahead log and shared-memory
file, and the two lock files.

The last change is the newest modification time among the index files, without
`open.lock`, `write.lock`, the shared-memory file, and an empty write-ahead log.
A read-only question creates the shared-memory file and an empty log and removes
them again, so it does not move the value; a pending write does. The field is
`last_change`, and the report says "last change".

### Held means a lock is held

The list probes `write.lock` and `open.lock` with a shared, non-blocking lock,
through `os.Root` and without `O_CREATE`: a missing lock file means not held,
the probe creates nothing, and two lists do not exclude each other. The removal
takes both locks exclusively and holds them until the entry is gone. A run
holds an index while it opens or writes it. A session that keeps an index open
after opening holds no lock; the command does not detect it. On Linux the open
index keeps working from the unlinked file; on Windows the removal fails. On a
system without advisory file locks, no entry is reported held and a removal of
an entry in use is refused. The proposal and the spec state these limits.

### Removal by folder or by id

The removal first `Lstat`s the candidate id through the cache root. A missing
entry, a file, or a link is refused with status 1; only a directory is
removed. An id is exactly 32 lowercase hex characters. A folder argument is
resolved the way the index was: `index.ResolveRoot` when the folder exists,
otherwise the cleaned absolute path. A folder path that is itself 32 hex is
treated as a folder when that folder exists, and as an id otherwise.

The recorded folder is compared with the resolved folder only when the index is
readable; a mismatch is refused. A damaged index is removed by its id, where no
comparison is possible. The cache base is opened with `os.Root`; the entry is
renamed inside it to `.removing-<id>-<random>`, then removed with
`Root.RemoveAll`, so a crafted id cannot leave the cache and a read-only base
fails before anything is half deleted. The folder, the notes, and the
configuration are never touched.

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
when unknown), `size` in bytes, `last_change` as RFC 3339 (empty when unknown),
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
(the log and shared-memory files, a link, a hard link), the last change, the JSON,
the removal by folder and by id, a missing id, a 32-hex file, the refusal while
a writer holds the lock, an open-idle index, a folder that is gone, a read-only
cache, a missing cache, and a `cache list` while a writer runs. A command test
runs with no configuration.

## Decisions Made During Implementation

Choices the design left open, decided while applying the change:

- **Where the reader lives.** `internal/index/cache.go`, beside the lock
  names and `MetaRootPath`, with the lock probe in `probe_flock.go` and
  `probe_other.go`; no new package.
- **The folder read and a pending journal.** The folder is read first as an
  immutable file, which writes nothing. An indexing run records `root_path`
  in a write-ahead-log transaction, so that read misses it while a journal is
  pending; only then is the file read again in SQLite's read-only mode, which
  reads the log and may update the shared-memory file. This keeps the spec's
  "a pending journal: the folder is still named"; both reads set
  `trusted_schema(0)` and `query_only(1)`.
- **The probe takes a shared lock.** `cache list` tests each lock with a
  shared, non-blocking `flock` and releases it at once; a run's exclusive
  lock excludes it, and two lists do not exclude each other.
- **The removal holds the locks.** `cache remove` takes both lock files
  exclusively without waiting and keeps them until the entry is gone, so no
  run starts on the entry between the check and the removal. A run that
  starts meanwhile waits for the lock and then builds a new index.
- **The removal renames first.** The entry is renamed inside the cache base
  to `.removing-<id>-<random>`, then removed with `Root.RemoveAll`. The rename
  takes the entry out of the cache in one step, so a read-only cache base is
  refused with nothing changed, never half deleted. A name that is not 32 hex
  is not an entry; if the deletion fails after the rename, the command exits
  1 and names that directory.
- **The last change counts the index files only.** The lock files, the
  shared-memory file, and an empty write-ahead log are left out; a non-empty
  log is a pending change. A symbolic link's time is the time it was made.
- **The list order.** Largest first, then by id: the list is read to find
  what to reclaim. `ListCache` itself returns the entries by id.
- **A folder that is gone.** Its path is made absolute, with `~` expanded; if
  no entry has that id, the path with the links in its existing part
  resolved is tried, which is how the index was keyed.
- **An existing folder named like an id.** It is a folder, as the spec says;
  when it has no index, the refusal says it was taken as a folder and how to
  name the id.
- **`IDXR_FOLDER` and `IDXR_WORKSPACE`.** Ignored by `cache`, which reads no
  workspace; they are not a usage error.
- **The document.** `caches` is always present (`[]` on a usage error); for
  `remove` it holds the removed entry. `total` and `count` are present for
  every `size` document and `removed` for every `remove` document, `""` when
  nothing was removed.
- **A run waiting on a lock during a removal.** Found in the security
  review: a run that waited on `open.lock` or `write.lock` while the entry was
  removed would take the lock on the deleted file, which no other run sees,
  and a writer would index into deleted files. `lockFile` now checks, once it
  holds the lock, that the file is still the one at the path and not deleted,
  and opens it again when it is not. A waiter on `open.lock` makes the
  directory again and takes the live lock; a waiter on `write.lock`, whose
  index is gone, fails with status 1.
- **The open-idle limit, observed.** When an index open in a session is
  removed, that session's next update cannot create its write lock in the
  removed directory, fails with status 1, and does not recreate the entry.
  A test records this.

## Risks / Trade-offs

- **An open but idle session is not detected.** → The spec states it; the lock
  is the only record the command can see.
- **A pending write is the last change.** → The field is the last change to
  the index files; a question that only reads does not move it.
- **A damaged or empty entry has no folder.** → The id is the removal path.
- **Hard links count twice.** → The size is an upper bound.
- **A list during a write may show no folder.** → The id is still present; the
  name returns after the write.
