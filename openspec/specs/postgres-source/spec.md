# postgres-source Specification

## Purpose

Keeps a local, searchable Markdown description of a PostgreSQL database schema,
so a question can cite a table, view, function, or type beside a note.

## Requirements

### Requirement: The managed folder and the state

Generated files SHALL be kept in a managed `Database` folder: inside the
selected workspace's folder by default, or in the absolute `db.folder` when it
is set. A hidden database there, `.idxr-db.db`, SHALL record a schema version,
the connection identity, the last sync, and the last error, and SHALL be mode
0600 in a folder created 0700. A lock SHALL serialize writers; a second writer
SHALL fail and say so. The indexer SHALL skip the hidden state.

#### Scenario: The first object

- **WHEN** the first object is written
- **THEN** it is a Markdown file under `<workspace>/Database/<schema>/<kind>/`,
  and the state is hidden beside it

#### Scenario: A folder outside the workspace

- **WHEN** `db.folder` names an absolute folder
- **THEN** the files and the hidden state are written there

#### Scenario: A newer state

- **WHEN** the state records a version this build does not know
- **THEN** it is refused, named, and not changed

#### Scenario: A damaged state

- **WHEN** the state cannot be read
- **THEN** it is moved aside and reported, and a new state is made

#### Scenario: The indexer skips the state

- **WHEN** the workspace is indexed
- **THEN** the hidden state, its journal, its lock, and its temporary files are
  not read

#### Scenario: Another run is writing

- **WHEN** a second sync starts while another holds the lock
- **THEN** the status is 1 and the message says another run is writing

### Requirement: The folder is a real folder

The `Database` folder, or the `db.folder` that is used, SHALL be a real folder:
a symbolic link, a file of that name, or any other non-folder SHALL be refused.
Every file operation SHALL be confined to it. A state row that names anything
but a generated file name SHALL be dropped without touching a file.

#### Scenario: A symbolic link

- **WHEN** the folder is a symbolic link
- **THEN** the run refuses it and writes nothing through the link

#### Scenario: A file at the name

- **WHEN** the folder path is a regular file
- **THEN** the run refuses it and changes nothing

#### Scenario: An edited state row

- **WHEN** a state row names a file outside the generated names
- **THEN** the row is dropped and the named file is not touched

### Requirement: Setup records the connection

`db setup` SHALL take the host, port, database, user, and sslmode (port 5432 and
sslmode `prefer` by default), verify them by connecting in a read-only
transaction, and only then write them to the configuration and store the
password in the keyring. The password SHALL NOT be written to the configuration
file. Host, database, and user SHALL be required.

#### Scenario: A completed setup

- **WHEN** setup connects with the given values
- **THEN** the host, port, database, user, and sslmode are in the configuration
  and the password is in the keyring

#### Scenario: The password stays out of the file

- **WHEN** setup writes the configuration
- **THEN** the file holds the connection values and not the password

#### Scenario: The connection is refused

- **WHEN** the server refuses the host, user, or password
- **THEN** setup exits 1, names the failure without the password, and writes
  nothing

#### Scenario: Setup without a terminal

- **WHEN** setup runs with no terminal, all connection values given by flags or
  variables, and `IDXR_DB_PASSWORD` set
- **THEN** it verifies and writes the settings without drawing a screen

#### Scenario: Setup is missing a value

- **WHEN** setup runs with no terminal and a required value absent
- **THEN** it exits 2 and names the flag or variable

### Requirement: The password source

The password SHALL come from the operating system keyring, then from
`IDXR_DB_PASSWORD`. When a keyring is available, setup SHALL store the password
there. When none is available, setup SHALL require the variable, store nothing,
and each sync SHALL read the variable. With neither a keyring nor the variable,
setup SHALL refuse and say where the password can come from.

#### Scenario: No keyring, with the environment

- **WHEN** the machine has no keyring and `IDXR_DB_PASSWORD` is set
- **THEN** setup verifies with it, writes the connection, and stores no password

#### Scenario: No keyring, no environment

- **WHEN** the machine has no keyring and `IDXR_DB_PASSWORD` is not set
- **THEN** setup refuses and says where the password can come from

#### Scenario: The keyring is used first

- **WHEN** the keyring holds a password and `IDXR_DB_PASSWORD` is also set
- **THEN** the keyring value is used

### Requirement: The database is read only

Every sync SHALL read the catalog in one read-only transaction and SHALL write
nothing to the database. It SHALL copy every non-system schema and the ordinary
and partitioned-parent tables, views, materialized views, functions,
procedures, types, triggers, and extensions in it. It SHALL skip system
schemas, child partitions, foreign tables, sequences, and extension-owned
objects.

#### Scenario: A read-only transaction

- **WHEN** a sync reads the catalog
- **THEN** the transaction is read-only and no write statement is issued

#### Scenario: Every non-system schema

- **WHEN** the database holds user schemas and the system schemas
- **THEN** the user schemas are copied and `pg_catalog`, `information_schema`,
  and temporary schemas are skipped

#### Scenario: Partitioned tables

- **WHEN** a partitioned table has child partitions
- **THEN** the parent is copied and its child partitions are skipped

#### Scenario: Other relations are skipped

- **WHEN** the database holds a foreign table or a sequence
- **THEN** it is not copied

### Requirement: Extensions are listed

Extensions SHALL be written under `extensions/`, one file per extension, naming
its version, schema, and comment. An extension-owned table, view, function,
type, trigger, or other object SHALL NOT be copied as an object of its schema;
the extension file names the extension instead.

#### Scenario: An extension is listed

- **WHEN** the database has an installed extension
- **THEN** the extension has a file under `extensions/`

#### Scenario: Its objects are skipped

- **WHEN** an extension owns a table, view, function, or type
- **THEN** that object is not copied as an object of its schema

### Requirement: Each object becomes a Markdown file

Sync SHALL write one Markdown file per object in
`<schema>/{tables,views,functions,types}` or `extensions/`. The file SHALL start
with the object's kind, schema, name, and database, then the catalog details: a
relation's columns, defaults, constraints, indexes, comments, and triggers; a
view's definition and columns; a function's signature, language, volatility,
return type, and body; and a type's definition. Materialized views SHALL be
under `views/`.

#### Scenario: A table

- **WHEN** an ordinary table is copied
- **THEN** its file names the table, its schema, and the database, and lists its
  columns, types, defaults, constraints, indexes, comment, and triggers

#### Scenario: A view

- **WHEN** a view is copied
- **THEN** its file holds the view definition and columns under `views/`

#### Scenario: A materialized view

- **WHEN** a materialized view is copied
- **THEN** its file is under `views/` and holds its definition and indexes

#### Scenario: A function or procedure

- **WHEN** a function or a procedure is copied
- **THEN** its file holds the signature, argument types, return type, language,
  volatility, and body

#### Scenario: A type

- **WHEN** a type is copied
- **THEN** its file holds its definition: enum labels, a domain base, range
  bounds, or composite attributes

#### Scenario: A header value cannot forge a line

- **WHEN** a name, schema, or comment holds a line break or a control character
- **THEN** it is written on one escaped line and cannot start another header line
  or a link

### Requirement: Function bodies are capped

A function or procedure body SHALL be included and SHALL be capped at 256
kibibytes; when it is cut, a note SHALL name the original size. A generated
body SHALL be fenced with a run of backticks longer than any run inside it.

#### Scenario: A long body is cut

- **WHEN** a function body is larger than the cap
- **THEN** the file holds the first part, a note names the original size, and the
  run continues

#### Scenario: A body holds backticks

- **WHEN** a body holds a run of backticks
- **THEN** the fence is longer than that run and the body stays inside it

#### Scenario: A SQL-standard body

- **WHEN** a function or procedure uses a SQL-standard body
- **THEN** its file includes that body

### Requirement: File names are safe and unique

Each file name SHALL be built from the sanitized schema and object name, with
`object` used when nothing usable remains, and each component SHALL be at most
100 bytes: a longer base is cut and gets a short identity hash. An overloaded
function SHALL carry its argument types in its name. Another file-name
collision SHALL append the object id; a schema directory collision SHALL append
a short hash of the schema name. Only a generated file name SHALL be written or
removed.

#### Scenario: An unsafe name

- **WHEN** an object name holds a path separator, a control character, or no
  ASCII letter or digit
- **THEN** the file name is sanitized and `object` is used when nothing remains

#### Scenario: Overloaded functions

- **WHEN** two functions share a schema and name with different argument types
- **THEN** each file name carries its argument types

#### Scenario: Another collision

- **WHEN** two objects would get the same file name
- **THEN** the object id is appended to the later name

#### Scenario: A schema name collision

- **WHEN** two schema names sanitize to the same directory name
- **THEN** a short hash of the schema name is appended to the later directory

#### Scenario: A long name

- **WHEN** a sanitized name or argument list is longer than 100 bytes
- **THEN** it is cut, a short identity hash is appended, and the component stays
  within the file system limit

### Requirement: Sync is incremental

Every sync SHALL read the full catalog. It SHALL write an object's file when
the generated content differs from the recorded hash, when the local file is
missing, or when its content no longer matches the recorded hash, and SHALL
keep an unchanged file and its row. It SHALL update the state only after the
file is written. A failed rendering or write SHALL keep the old file and row,
with the error recorded for the next run.

#### Scenario: An unchanged object

- **WHEN** the generated content matches the recorded hash and the local file is
  intact
- **THEN** the file is not written again

#### Scenario: A changed object

- **WHEN** the catalog or the generated content changed
- **THEN** the file is written again and the row records the new hash

#### Scenario: A hand-edited file

- **WHEN** a generated file was edited locally
- **THEN** it is written again from the catalog

#### Scenario: A failed object

- **WHEN** rendering one object's Markdown or writing its file fails
- **THEN** its old file and row stay, the error is recorded, and the run
  continues

#### Scenario: A lost state

- **WHEN** the state is gone and generated files remain
- **THEN** no file is removed, a matching file whose header names the object is
  reused, and any other file is left and reported

### Requirement: Removals need a complete catalog

A sync SHALL remove a recorded local file only when the object is gone from the
catalog, and only after every catalog query completed. A failed or interrupted
catalog read SHALL remove no file. A file whose header no longer names its
recorded object SHALL be left and named.

#### Scenario: A deleted object

- **WHEN** a recorded object is dropped from the database and the catalog read
  completed
- **THEN** its local file is removed and its row is dropped

#### Scenario: A failed catalog read

- **WHEN** a catalog query fails
- **THEN** the run exits 1 and no local file is removed

#### Scenario: An interrupted read

- **WHEN** the run is interrupted while reading the catalog
- **THEN** no local file is removed

#### Scenario: A recorded file that no longer names its object

- **WHEN** a state row names a generated file whose header does not name the row's
  object
- **THEN** the file is not replaced or removed, and it is named in the report

### Requirement: Samples are explicit

Samples SHALL be off by default. `db sync --samples N` SHALL copy up to N rows
from every ordinary or partitioned table: N is an integer from 0 to 5, a value
above 5 is capped at 5 with a note, and a negative or non-numeric value is a
usage error. Rows SHALL be ordered by the primary key, then `ctid`, then table
order. Cells SHALL be cut short, and binary values shown as a byte count. A
table the role cannot read SHALL be skipped and reported without stopping the
run.

#### Scenario: Samples are off by default

- **WHEN** `db sync` runs without `--samples`
- **THEN** no table file holds sample rows

#### Scenario: Samples are copied

- **WHEN** `db sync --samples 2` runs
- **THEN** each ordinary or partitioned table has up to 2 rows, ordered by the
  primary key, then `ctid`, then table order, with long cells cut short and
  binary values as byte counts

#### Scenario: N is above the cap

- **WHEN** `--samples 10` is given
- **THEN** at most 5 rows are copied and the summary notes the cap

#### Scenario: N is not a valid count

- **WHEN** `--samples -1` or `--samples abc` is given
- **THEN** the status is 2 and no sync runs

#### Scenario: A table the role cannot read

- **WHEN** the role cannot read a table
- **THEN** the table's schema file is written without samples, the skip is
  reported, and the next table is still sampled

#### Scenario: Views are not sampled

- **WHEN** `--samples` is given and the schema has a view
- **THEN** no rows are sampled from the view

### Requirement: The dry run writes nothing

`db sync --dry-run` SHALL list the additions, updates, and removals and SHALL
create no folder, state, lock, or file. It SHALL still connect and read the
catalog.

#### Scenario: A dry run

- **WHEN** the dry run finishes
- **THEN** the report lists what a real run would change and the folder is
  unchanged

#### Scenario: No folder yet

- **WHEN** the dry run runs on a workspace with no `Database` folder
- **THEN** no folder is created

### Requirement: The db commands

The tool SHALL provide `db setup`, `db sync`, and `db status`. Sync and status
SHALL take `--workspace` and `--json`; sync SHALL take `--dry-run` and
`--samples`; setup SHALL take the connection flags and `--json` and SHALL refuse
`--workspace`, `--dry-run`, and `--samples`. The summary and status SHALL go to
standard output, and progress and problems to standard error.

#### Scenario: The commands run

- **WHEN** each command runs
- **THEN** it finishes without drawing a screen and the summary or status is on
  standard output

#### Scenario: Setup takes no selection flag

- **WHEN** `db setup` is given `--workspace`, `--dry-run`, or `--samples`
- **THEN** the status is 2 and nothing is stored

#### Scenario: No setup

- **WHEN** sync or status runs before setup
- **THEN** it exits 1 and names `idxr db setup`

#### Scenario: A db command needs the active workspace

- **WHEN** sync or status runs with no workspace configured
- **THEN** it exits 1 and names the setup screen

### Requirement: A db run opens no index or model

`--folder` and a positional argument SHALL be usage errors, and `IDXR_FOLDER`
SHALL be ignored. Sync and status SHALL open neither the index nor a model and
SHALL NOT apply the egress refusal, because the source sends no note to a
model. Setup and sync SHALL connect only to the configured PostgreSQL server;
status SHALL connect to nothing.

#### Scenario: A folder or a positional argument

- **WHEN** `db` is given `--folder` or a positional argument
- **THEN** the status is 2 and nothing runs

#### Scenario: An unconfirmed remote model

- **WHEN** the workspace uses a remote model whose egress was not confirmed
- **THEN** `db sync` runs, because the source sends no note to a model

#### Scenario: No index is touched

- **WHEN** `db sync` completes
- **THEN** no index file was created or changed

#### Scenario: An unknown workspace

- **WHEN** `--workspace` names a workspace that does not exist
- **THEN** the status is 1 and the message names `idxr workspace list`

### Requirement: The db JSON document

Every `--json` document SHALL carry `version`, `command`, `action`, `ok`,
`folder`, `problems`, and `error`. A sync document SHALL add `listed`,
`written`, `unchanged`, `removed`, `failed`, `sampled`, and `dry_run`. A status
document SHALL add `host`, `port`, `database`, `user`, `objects`, `last_sync`,
and `last_error`. A setup document SHALL add `host`, `port`, `database`, `user`,
and `folder`.

#### Scenario: A sync document

- **WHEN** `db sync --json` runs
- **THEN** the document holds `listed`, `written`, `unchanged`, `removed`,
  `failed`, `sampled`, `dry_run`, and the shared keys

#### Scenario: A status document

- **WHEN** `db status --json` runs
- **THEN** the document holds `host`, `port`, `database`, `user`, `objects`,
  `last_sync`, `last_error`, and the shared keys

#### Scenario: A setup document

- **WHEN** `db setup --json` runs
- **THEN** the document holds `host`, `port`, `database`, `user`, `folder`, and
  the shared keys

### Requirement: The status report

`db status` SHALL print the configured host, port, database, user, folder, last
sync, object count, and last error. Before the first sync it SHALL print zero
counts, create no folder, state, or lock, and exit 0. It SHALL NOT connect to
the database or read the password. A damaged or newer state SHALL make it exit
1 and change nothing; a damaged state SHALL point to the next sync.

#### Scenario: Status before the first sync

- **WHEN** `db status` runs on a workspace with no state
- **THEN** it prints zero counts, creates nothing, and exits 0

#### Scenario: Status with objects

- **WHEN** `db status` runs after a sync
- **THEN** it names the connection, the last sync, the object count, and the
  last error

#### Scenario: A damaged state

- **WHEN** `db status` runs on a state that cannot be read
- **THEN** it exits 1, names the damage and the next sync, and changes nothing

#### Scenario: A newer state

- **WHEN** `db status` runs on a state from a newer build
- **THEN** it exits 1, names the newer state, and leaves it alone

### Requirement: Only recorded files are removed

The tool SHALL remove only a file the state recorded, and SHALL write only a
file whose name it generated. It SHALL replace or remove a recorded file only
while the file's header names the recorded object. It SHALL leave and report
any other file in the managed folder.

#### Scenario: A user file

- **WHEN** the managed folder holds a note the user wrote
- **THEN** it is not removed or overwritten, and is named once in the report

#### Scenario: A lost state

- **WHEN** the state is gone and generated files remain
- **THEN** no generated file is removed on that run

#### Scenario: A recorded file that no longer names its object

- **WHEN** a state row names a file of the generated form whose header does not
  name the row's object
- **THEN** the file is not replaced or removed, and it is named in the report

### Requirement: The folder belongs to one database

The state SHALL record the host, port, and database the files were copied from.
A sync SHALL change nothing when the configured connection is not the one the
state records; it SHALL exit 1, name both connections, and create no lock file.

#### Scenario: A folder copied from another database

- **WHEN** a sync runs for a host or database other than the one the state records
- **THEN** it exits 1, names both connections, and removes or writes no file

#### Scenario: No hidden file is made on refusal

- **WHEN** the refusal finds no lock file in the folder
- **THEN** no lock file is created

#### Scenario: The host case does not matter

- **WHEN** only the case of the host differs from the recorded host
- **THEN** the connection is accepted

#### Scenario: The database name keeps its case

- **WHEN** the configured database differs from the recorded one only in letter
  case
- **THEN** it is treated as another database and refused

### Requirement: The password is never shown

The database password SHALL NOT appear in standard output, standard error, an
error message, the JSON document, the configuration file, or a generated file.

#### Scenario: A connection failure

- **WHEN** the connection fails
- **THEN** the message carries no password

#### Scenario: A sync failure

- **WHEN** a sync fails
- **THEN** the problems and the error carry no password

#### Scenario: Status never reads the password

- **WHEN** `db status` runs
- **THEN** it does not read the keyring or connect

### Requirement: Setup warns about copied secrets and samples

Setup SHALL warn that function bodies, defaults, and comments can contain
secrets, that sampled rows are copied into the indexed folder and can reach a
remote model, that samples are off by default, and that a read-only transaction
and a read-only database role are recommended.

#### Scenario: The warning

- **WHEN** setup runs
- **THEN** the warning names function bodies, defaults, comments, sampled rows,
  the remote model risk, the off-by-default rule, and the read-only advice

#### Scenario: The default is stated

- **WHEN** setup shows the warning
- **THEN** it says samples are off by default and no rows are copied unless
  `--samples` is given
