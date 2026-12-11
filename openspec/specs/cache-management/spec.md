# cache-management Specification

## Purpose

Lets a person see the index cache and reclaim one index without deleting every
index and the configuration.

## Requirements

### Requirement: The cache commands

The tool SHALL accept `cache list`, `cache size`, and `cache remove
<folder-or-id>`, each with `--json` only; any other flag SHALL be a usage
error. The argument of `remove` SHALL be a folder path or an id `list` shows.
An existing folder path SHALL win over an id. An id SHALL be 32 lowercase hex
characters, the index directory's name. The commands SHALL run without a
configuration and SHALL open no search index, workspace, or model.

#### Scenario: List the cache

- **WHEN** `idxr cache list` runs
- **THEN** it reports one entry per 32-hex directory in the cache

#### Scenario: The total

- **WHEN** `idxr cache size` runs
- **THEN** it reports the summed size and the number of entries

#### Scenario: Remove one index

- **WHEN** `idxr cache remove <folder-or-id>` runs for an entry no run holds
- **THEN** that entry is removed and the others are kept

#### Scenario: A usage error

- **WHEN** `cache` has no subcommand, an unknown one, an extra argument, or a
  flag other than `--json`
- **THEN** the status is 2 and nothing is read or removed

### Requirement: An entry is a 32-hex directory

Every 32-hex directory in the cache SHALL be an entry, whether or not it holds
an index. Each entry SHALL give its id, the size of the directory, the time of
its last change, and whether a run holds it. A directory that holds no index SHALL
still be an entry, with no folder.

#### Scenario: A normal entry

- **WHEN** an index was built for a folder
- **THEN** its entry names its id, that folder, its size, its last change, and
  whether a run holds it

#### Scenario: An empty directory

- **WHEN** a 32-hex directory holds no index
- **THEN** it is an entry with its id, its size, and no folder

### Requirement: The folder is read without the schema gate

The tool SHALL read the indexed folder from the index's metadata without the
schema-version gate. An index of an older schema, or one with a pending
journal, SHALL have its folder read and named. An index with no recorded
folder, or a damaged one, SHALL be listed with its folder unknown and its id,
size, and lock state reported.

#### Scenario: An older schema or a pending journal

- **WHEN** an index records an older schema, or a journal is pending
- **THEN** its folder is still read and named

#### Scenario: A damaged index

- **WHEN** the index cannot be read
- **THEN** its entry names its id and no folder, and its size is reported

### Requirement: The size is the whole index directory

`cache size` and each entry SHALL count every file of an entry, including its
write-ahead log and shared-memory file. The size SHALL NOT follow a symbolic
link; a link SHALL count as its own length. A hard link with another name
inside the entry SHALL count for each name.

#### Scenario: The log and shared-memory files count

- **WHEN** an entry holds `index.sqlite`, `index.sqlite-wal`, and
  `index.sqlite-shm`
- **THEN** all three are counted

#### Scenario: A link is not followed

- **WHEN** an entry holds a symbolic link to a file outside it
- **THEN** the size is the link's own length

### Requirement: A held or missing entry is not removed

`cache remove` SHALL refuse an entry that is not an existing directory, an
entry a run holds, and an argument that names no entry, with the argument
named, nothing changed, and status 1. A run holds an index while it opens it
or writes it, through the index's lock files; a session that keeps an index
open after opening holds no lock, and the command does not detect it. On a
system without advisory file locks, no entry SHALL be reported held, and a
removal of an entry in use SHALL be refused.

#### Scenario: A run holds the index

- **WHEN** `cache remove` names an entry whose open or write lock is held
- **THEN** the entry is kept, the reason is reported, and the status is 1

#### Scenario: A missing id or a 32-hex file

- **WHEN** the argument is an id with no entry, or a 32-hex regular file
- **THEN** nothing is removed and the status is 1

#### Scenario: An open but idle session

- **WHEN** a session keeps the index open and holds no lock
- **THEN** the entry is removed, because the lock is the only record the
  command can see

#### Scenario: No index for the folder

- **WHEN** `cache remove` names a folder or id with no entry
- **THEN** nothing is removed and the status is 1

#### Scenario: The folder is already gone

- **WHEN** the folder was deleted but its index remains
- **THEN** the index is removed by the folder path the list reports, or by its
  id

#### Scenario: A damaged index is removed by its id

- **WHEN** `cache remove` names the id of an index whose folder cannot be read
- **THEN** the entry is removed and the status is 0

#### Scenario: A system without advisory locks

- **WHEN** the system has no advisory file lock
- **THEN** no entry is reported held, and a removal of an entry in use is
  refused

### Requirement: Removal touches only the cache

`cache remove` SHALL remove the entry's directory only. It SHALL NOT touch the
folder, its notes, the configuration, or another entry. It SHALL check the
recorded folder when the index is readable and refuse a folder that differs.
The removal SHALL be confined to the cache directory, and a link SHALL NOT be
followed.

#### Scenario: The notes are untouched

- **WHEN** an entry is removed
- **THEN** the indexed folder, its notes, and the configuration are unchanged

#### Scenario: A recorded folder differs

- **WHEN** a removable index records a folder other than the one given
- **THEN** nothing is removed and the status is 1

### Requirement: The cache document

With `--json`, every `cache` command SHALL write one document with `version`,
`command` (`cache`), `action` (`list`, `size`, or `remove`), `ok`, `caches`,
and `error`. `caches` SHALL be the list of entries with `id`, `folder` (empty
when unknown), `size`, `last_change` (empty when unknown), and `held`.

#### Scenario: A list document

- **WHEN** `cache list --json` runs
- **THEN** the document holds the entries and the shared keys

#### Scenario: A usage error document

- **WHEN** a usage error is given with `--json`
- **THEN** the document is written with `ok` false

### Requirement: The size and remove documents

`cache size --json` SHALL add top-level `total` and `count`, and fill `caches`
with the entries it summed. `cache remove --json` SHALL add top-level
`removed` as the id.

#### Scenario: A size document

- **WHEN** `cache size --json` runs
- **THEN** the document holds `caches`, `total`, and `count`

#### Scenario: A remove document

- **WHEN** `cache remove <folder-or-id> --json` succeeds
- **THEN** the document holds `removed` and the shared keys

### Requirement: The cache base can be absent or read-only

A missing cache directory SHALL make `list` and `size` report no entries and
exit 0; `remove` SHALL exit 1 and name the cause. A read-only cache directory
SHALL make `list` and `size` work and `remove` exit 1.

#### Scenario: No cache directory

- **WHEN** `cache list` runs and the cache directory does not exist
- **THEN** it reports no entries and exits 0

#### Scenario: A read-only cache

- **WHEN** `cache remove` runs and the cache directory is read-only
- **THEN** nothing is removed and the status is 1
