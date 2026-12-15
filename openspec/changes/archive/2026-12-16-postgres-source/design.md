# Design

## Context

See `proposal.md` for the motivation and `specs/postgres-source/spec.md` for
the required behavior.

The project already has three external-source patterns to reuse:

- `internal/web`: a managed folder inside the workspace, a hidden SQLite state
  beside it, a lock, atomic writes, only recorded files touched, and the
  indexer reading the Markdown.
- `internal/gdocs`: a managed folder, a hidden SQLite state bound to one
  account, a lock, generated names, a file header that names the object, and a
  sync that removes only recorded files after a complete listing.
- `internal/mail`: an account and password configured once, a password in the
  keyring with an environment variable for headless use, and a folder that may
  live outside the corpus.

The indexer reads Markdown and skips hidden entries. The configuration and the
keyring already hold a secret per source (`mail`, `google`). The `Database`
folder is a third managed-source exception, beside `Web` and `Google Docs`.

## Goals / Non-Goals

**Goals**

- A local Markdown description of a PostgreSQL database schema, with a header
  that names the object, so a question can cite a table, view, function, or
  type.
- Read-only catalog access in one snapshot, with no write to the database.
- An incremental sync, a dry run, a status, explicit samples, and a removal
  rule limited to recorded files.
- The password in the keyring or `IDXR_DB_PASSWORD`, never in a file or a
  message.
- No change to the indexer or the chunk schema.

**Non-Goals**

- Database engines other than PostgreSQL.
- Any write to the database, text-to-SQL at question time, schema diffs, or an
  entity diagram.
- Samples for views, or automatic redaction of secrets in function bodies,
  defaults, comments, or sampled rows.
- Sequences, foreign tables, indexes as separate files, or child partitions as
  separate files.
- A local PostgreSQL server or an embedded database for tests.

## Decisions

### D1. A managed source, with an optional folder outside the corpus

`db sync` writes Markdown into `<workspace>/Database` by default, or into the
absolute `db.folder` when it is set. A hidden state `.idxr-db.db` and a lock
`.idxr-db.lock` sit beside the generated files. The indexer reads the
`Database` folder as notes and skips the hidden entries.

When `db.folder` is set, the folder is a folder of its own outside every
workspace, cache, and configuration directory, like the mail folder. It may not
exist yet and is created on the first sync. Files written outside the indexed
folder are not indexed with any workspace; the user can index them for a run
with `idxr index --folder <db.folder>`, or leave `db.folder` empty so the schema
is written into the selected workspace's `Database` folder. The design keeps
that choice explicit instead of writing outside the corpus silently.

The alternative, teaching the indexer a `.db` or SQL file kind, would put a
PostgreSQL client, credentials, and a remote service inside every index run.

### D2. A read-only catalog client

The client uses `github.com/jackc/pgx/v5` through `database/sql`, a pure-Go
driver so `CGO_ENABLED=0` still builds. It opens a transaction with
`ReadOnly: true` and repeatable-read isolation, so every catalog query sees one
snapshot and the server refuses a write even if a query was wrong. The role
recommendation in the help and README is a role with `SELECT` only.

Every query is fixed SQL with bound parameters where values are needed.
Catalog names never become SQL text except as whole identifiers quoted with
`pgx.Identifier`, and only for sample queries. The client never issues `INSERT`,
`UPDATE`, `DELETE`, `CREATE`, `ALTER`, or `DROP`.

The connection is configured from a pgx configuration struct, not a URL that
embeds the password. Errors are scrubbed of the password and the connection
string before they are shown, logged, or stored, in the same way `internal/gdocs`
scrubs a token.

The work is behind a small catalog interface, so the rendering, state, sync,
and command tests use a fake catalog and need no PostgreSQL server. The real
pgx implementation is exercised by an opt-in integration test against a real
server when a test variable names one.

### D3. What is copied

Every non-system schema is read: schemas whose name does not start with `pg_`
or `pg_temp`, and that is not `information_schema`. Within a schema:

- Ordinary tables (`pg_class.relkind = 'r'`) and partitioned parents (`'p'`).
  A child partition (`relispartition`) is skipped; its rows are in the parent's
  definition.
- Views (`'v'`) and materialized views (`'m'`). Materialized views are written
  under `views/`.
- Functions and procedures (`pg_proc.prokind` `f` and `p`). Aggregates, window
  functions, and operators are not copied.
- User-defined types (`pg_type`) that are not automatically generated array or
  relation row types: enums, domains, ranges, composite types, and base types.
- Non-internal triggers (`pg_trigger`) on a copied relation. They are rendered
  in the relation's file, not as separate files.
- Installed extensions (`pg_extension`), one file each under `extensions/`.

An object owned by an extension is skipped as an object of its schema: the
catalog queries exclude members of `pg_depend` with `deptype = 'e'`. The
extension's own file lists its name, version, schema, and comment. System
objects are never copied. Foreign tables, sequences, indexes as separate files,
and child partitions are not copied; constraints, indexes, and triggers travel
with their relation.

The catalog read is a fixed set of queries (schemas, relations, columns,
constraints, indexes, triggers, functions, types, extensions) grouped in
memory by object. A failure of any query fails the run and removes nothing. A
per-object failure is a failure to render that object's Markdown or to write
its file; it keeps the old file and row and records the error.

### D4. The file form and names

The layout under the `Database` folder is:

```
Database/
  extensions/<name>.md
  <schema>/tables/<name>.md
  <schema>/views/<name>.md
  <schema>/functions/<name>.md
  <schema>/types/<name>.md
```

One file per object. The file starts with a small header:

```
# <name>

Kind: <table | partitioned table | view | materialized view | function | procedure | type | extension>
Schema: <schema>
Database: <database>
Object: <identity>
```

`Object:` is the identity the state records and the value a later run checks
before it replaces or removes the file: for example `table public.orders`,
`function public.order_total(integer, text)`, or `extension pgcrypto`. Every
header value is cleaned to one line and escaped so it cannot forge another
header line or a link.

The body holds the catalog details:

- A table: its partition key when partitioned, its comment, columns with type,
  nullability, default, and comment, primary-key, unique, check, foreign-key,
  and exclusion constraints from `pg_get_constraintdef`, indexes from
  `pg_get_indexdef`, and triggers from `pg_get_triggerdef`.
- A view: its definition from `pg_get_viewdef`, columns, and comment.
  A materialized view: definition, columns, indexes, and comment.
- A function or procedure: its identity arguments, argument list, return type,
  language, volatility, and definition from `pg_get_functiondef`, which covers
  both a plain `prosrc` body and a SQL-standard body stored in `prosqlbody`.
  The body is capped at 256 kibibytes; a cut body ends with a note naming the
  original byte size. A generated body is fenced with more backticks than the
  longest run inside it.
- A type: enum labels, a domain's base type, default, and constraints, a
  range's subtype, or a composite type's attributes.
- An extension: version, schema, and comment.

Comments and default expressions are cleaned to one line and escaped as prose;
catalog definitions and bodies are written in fenced blocks with a safe fence.
File names are built from a sanitized schema and object name, folded to ASCII
letters, digits, and hyphens, with `object` when nothing usable remains. A
function or procedure file name includes the sanitized argument types when it
has any, so overloads differ. Each name component is at most 100 bytes: a
longer sanitized base is cut and given `-` plus eight hexadecimal digits of a
hash of the full identity, so a long argument list still gets a unique and
filesystem-safe name. Objects are ordered by identity before names are
assigned; any remaining collision appends the catalog object id, and a schema
directory collision appends a short hash of the original schema name. Only a
name that matches the generated form (directory segments and file name) is
ever written or removed. Document file operations go through `os.Root` on the
managed folder; the lock is opened through that `os.Root`, while the state and
its damaged copy are opened by path inside the verified folder, as
`internal/web` and `internal/gdocs` do, because SQLite needs a path. The folder
is checked again just before the state path is opened and after it opens; a
swap of the folder for a link in that narrow interval remains a residual window
inherited from the same pattern.

Files are written through a hidden temporary file at mode 0600 and renamed
into place. The managed folder is created 0700.

### D5. Incremental sync and removals

Every sync reads the full catalog; the catalog has no reliable change token
for all the object kinds, so change detection is by content. For each object
the sync renders the Markdown and compares its SHA-256 with the row's recorded
hash. An object whose hash matches, whose file is intact, and whose row
identity matches is left alone. A new or changed object is written and then
recorded. A row is updated only after its file is written. A failure to render
one object's Markdown or to write its file keeps that object's old file and row,
records the error, and lets the run continue.

A removal happens only after every catalog query completed. For each recorded
row whose object is not in the catalog, the sync first checks that the local
file still says it is that object in its header; only then is the file removed
and the row dropped. A file whose header no longer names the object is left
alone and reported; its row is dropped. A user file is never overwritten or
removed and is named once in the report.

A lost state removes nothing. A generated-name file whose header agrees with a
listed object is adopted and rewritten when its content differs; any other file
is left and reported. A renamed or moved object writes its new file and its old
recorded file is removed in the same run.

### D6. The folder and the state

The state is `.idxr-db.db` in the managed folder, a SQLite file with a schema
version, a `meta` table (schema version, connection identity, last sync, last
error) and an `objects` table (identity, kind, schema, name, file, content hash,
catalog object id, status, error, sync time). It uses the same version,
damage-repair, newer-state, rollback-journal, busy-timeout, lock, and
mode-0600 rules as `internal/gdocs` and `internal/web`. A damaged state is
moved aside as `.idxr-db.db.damaged-<time>` and a new one is made; a state from
a newer build is refused and left as it is.

The state records the connection identity: lower-cased host, the port, and the
database name as PostgreSQL has it (a quoted database name is case-sensitive).
A sync for another connection refuses before it creates the lock or changes any
file, naming both connections. The check is made read-only before the lock is
taken when no lock exists, and repeated after the lock for a state that appears
in between; a refusal leaves no hidden file. A state from a newer build is also
refused from a read-only check before the lock is made, and the state's mode is
narrowed only after its check succeeds, so a refusal leaves no lock and changes
no mode. The password is not part of the identity. `db status` reads the state
without a lock or the connection; a damaged or newer state makes it exit 1
without changing a file, and a damaged state points to the next sync for
repair.

A state row whose file is outside the generated directory and file form is
dropped without touching a file. The folder itself must be a real folder; a
symbolic link, a file at its name, or a link among its generated directories is
refused.

### D7. Samples

`--samples N` is off by default. N is an integer from 0 to 5; 0 means no
samples, as when the flag is absent, and a value above 5 is capped at 5 with a
note in the summary. A negative or non-numeric value is a usage error (exit 2).
Samples apply to every ordinary and partitioned table, not to views or
materialized views.

For a table with a primary key, rows are read ordered by its primary-key
columns; otherwise by `ctid` where the relation has one, otherwise in table
order. The select list is built from the catalog columns with each identifier
quoted; binary (`bytea`) columns are read as a byte count, and every other
column is read through text and cut to a fixed cell length before it is
written. The query asks for `LIMIT N` rows with a read bound, so a large value
is not pulled into memory.

The sample is a section in the table's file, under a heading that says how many
rows were read and from where. Each table's sample query runs inside its own
savepoint of the read-only catalog transaction. PostgreSQL aborts a transaction
at the first statement error, so when a table is refused the savepoint is
rolled back to, the table is reported as a problem, and the next table is still
sampled; the schema file is still written from the catalog without samples. A
failure of the catalog read itself is still a failed run.

Setup, help, and the README warn that samples copy real rows into the indexed
folder and that a remote model can read them.

### D8. The password and the keyring

The keyring entry is named `db:<user>@<host>:<port>/<database>` under idxr's
service, with the host lower-cased and the user and database names kept as
PostgreSQL has them. The password is resolved from the keyring first, then
`IDXR_DB_PASSWORD`, matching the mail source. `db setup` verifies the
connection before writing the configuration or the keyring. When a keyring is
available, setup stores the password there; when none is available, setup
requires the variable and stores nothing, and each sync reads the variable.
With neither keyring, variable, nor a terminal for setup, setup refuses and
names both places. When setup changes the connection identity, it deletes the
keyring entry of the previous identity after the new one is stored.

`db status` needs the `db` section, not the password: it reads the state and
never connects or reads the keyring. Setup, sync, and status scrub the password
from every error and never print it in the text or JSON output or store it in a
generated file. The rendered content of each object is passed through the same
scrubber before it is hashed and written, so the configured database password
never appears in a generated file. Other secrets in comments, defaults, bodies,
and samples are copied as they are.

### D9. The commands

- `db setup` takes `--db-host`, `--db-port`, `--db-database`, `--db-user`,
  `--db-sslmode`, `--db-folder`, and `--json`; the same values can come from
  `IDXR_DB_*` variables. It refuses `--workspace`, `--dry-run`, and `--samples`.
  On a terminal it asks for missing values and the password unseen; without a
  terminal it requires the values from flags, variables, or the file and the
  password from the keyring or `IDXR_DB_PASSWORD`. It resolves and checks
  `db.folder` when set, connects, verifies, and only then writes.
- `db sync` takes `--workspace`, `--json`, `--dry-run`, and `--samples N`. It
  refuses `--folder` and a positional argument and ignores `IDXR_FOLDER`, like
  `google sync`. It opens neither the index nor a model, and does not apply the
  egress refusal.
- `db status` takes `--workspace` and `--json`; it needs no connection and
  creates nothing before the first sync.
- The summary and status go to standard output; progress and problems go to
  standard error. A failed object does not fail the command: `sync` exits 0
  with `failed` counted. A failed run exits 1; an interrupted run exits 128 plus
  the signal number (`130` for `SIGINT`, `143` for `SIGTERM`).

A `db.folder` that is set is checked against every workspace folder, the file
system root and the home directory, the mail folder, and the cache,
configuration, and state directories, at setup, at sync, at `idxr config`, and
when a workspace is added, as the mail folder is; the mail folder is checked
against `db.folder` in the same places. `idxr config` also checks the folder of
a run, while the `db` commands ignore `IDXR_FOLDER` and so do not treat it as
an indexed folder. The default `<workspace>/Database` needs no such check
because it is inside its own workspace.

### D10. The JSON documents

Every document carries `version`, `command` (`db`), `action`, `ok`, `folder`,
`problems`, and `error`, and follows the same version-1 contract as `google`
and `web`. A sync document adds `listed`, `written`, `unchanged`, `removed`,
`failed`, `sampled`, and `dry_run`. A status document adds `host`, `port`,
`database`, `user`, `objects`, `last_sync`, and `last_error`. A setup document
adds `host`, `port`, `database`, `user`, and `folder`. No document ever carries
the password.

### D11. Security and privacy

The database is treated as untrusted input. Catalog names, comments,
definitions, and bodies are escaped and fenced before they become Markdown.
Only generated names are written or removed, a recorded file is replaced or
removed only while its header names its object, and every file operation stays
inside the verified folder through `os.Root`. The state schema is checked, and
a state file from another build is refused or moved aside by the same rules as
the other sources.

The transaction is read-only and the role recommendation is least privilege.
Function bodies, defaults, and comments can contain secrets, and samples can
contain real rows; the tool warns and leaves automatic redaction out of scope.
The sync sends no note to a model, so the model egress confirmation does not
apply; it connects only to the configured PostgreSQL server.

## Risks / Trade-offs

- **Function bodies and samples can hold secrets** → setup, help, and README
  warn; samples are off by default; a read-only role is recommended.
- **A large schema is many catalog rows and many files** → catalog queries are
  batch reads, files are bounded (a 256 KiB function body cap and short cells),
  and the state records one row per object.
- **A full catalog read each sync** → the catalog is small compared with the
  corpus; content hashes avoid rewriting unchanged files.
- **The role can read more than the schema** → only `SELECT` queries are issued
  in a read-only transaction; the user can grant a `SELECT`-only role.
- **A lost or damaged state** → files are left, matching files are adopted by
  their header, and the next complete sync rebuilds the state.
- **An outside `db.folder` is not indexed by the workspace** → the README says
  so; the user can index it for a run with `idxr index --folder <db.folder>`,
  or leave `db.folder` empty to keep the schema in the workspace.
- **No live PostgreSQL in the default test suite** → catalog work is behind a
  small interface with a fake for tests, plus an opt-in live test.

## Decisions made during apply

Choices the design left open, decided while implementing and verified by
the tests named in `tasks.md`:

- **One host.** `db.host` is one host name or address. A host list, a Unix
  socket directory, and a URL are refused by the configuration, so the
  keyring entry and the connection identity read back in one way.
- **Port and sslmode defaults.** An empty port or sslmode is always filled
  (5432, `prefer`), also for a section that is not set. A port the file
  writes as `0`, out of range, or not a number is refused, not defaulted.
- **Password precedence in setup.** A sync reads the keyring first, as
  specified. Setup also reads the keyring first, with or without a terminal:
  on a terminal, typing a password replaces the stored one, while Enter keeps
  the keyring password when it is set, or `IDXR_DB_PASSWORD` otherwise;
  without a terminal the keyring password is used when set, and
  `IDXR_DB_PASSWORD` otherwise. The password is taken as it is; it is not
  trimmed.
- **Generated content is scrubbed of the database password.** The rendered
  content of every object passes through the password scrubber before it is
  hashed and written, so the configured database password never appears in a
  generated file, including in a comment, default, body, or sampled row. Other
  secrets are not redacted.
- **A newer state is refused before the lock or a mode change.** The state
  version is read read-only before the lock is made, and the state mode is
  narrowed only after the check succeeds. The lock is opened through the
  verified folder's `os.Root`; the state and damaged copy still use a path
  because SQLite needs one, with the folder checked before and after that
  open.
- **Procedures include volatility.** A procedure's file has the `Volatility`
  line like a function's; only `Returns` is omitted for a procedure.
- **The keyring entry is unique per connection.** A `@` or `%` in a
  database name is written `%40` or `%25` in the entry name. Without that, a
  configuration could be edited to name another server and still find this
  connection's password.
- **No password in the clear on an unverified connection.** In every sslmode
  but `verify-full`, a server that asks for a cleartext password is refused:
  `require` checks no certificate and `verify-ca` no host name. A challenge
  the password is hashed for (`md5`, `scram-sha-256`) is answered, as every
  PostgreSQL client answers it; refusing `md5` would lock out the default
  setup of PostgreSQL 13 and older. Setup says so when sslmode is not
  `verify-full` and the host is not this machine.
- **Sampling runs no code of a table's or a type's owner.** Row security is
  off in the session, so a table whose policy applies to the role is refused
  by the server and reported as not sampled, and a value is written by the
  output function of its type (`format('%s', …)`), not by a cast.
- **`db.folder` and the state directory.** Beyond the cache and the
  configuration directory, a `db.folder` inside idxr's state directory, or
  holding it, is refused, as a workspace that holds it is.
- **Setup without a password exits 1**, like `mail setup`; status 2 is for
  a missing host, database, or user.
- **The connection takes its target only from idxr's settings.** Host, port,
  database, user, and sslmode never come from the `PG*` variables;
  `PGOPTIONS`, `PGTZ`, and `PGAPPNAME` are not sent. The TLS certificate
  variables of libpq are honored.
- **A fixed session.** The search path is `pg_catalog` only and the date,
  interval, time zone, and float output are fixed, so a definition and a
  sampled value do not depend on the role's settings and an unchanged schema
  gives an unchanged file.
- **Bounds.** A catalog statement has 2 minutes, a sample statement 10
  seconds, a lock wait 5 seconds, a connection check 1 minute, and a whole
  read 30 minutes. One protocol message is at most 64 MiB, one read keeps at
  most 512 MiB of text, and a database lists at most 100000 objects; past a
  bound the read fails as a whole and nothing is removed. A table without a
  primary key is ordered by `ctid`, which scans it; the 10 seconds are what
  keeps a very large one from holding the run, and it is skipped and
  reported.
- **PostgreSQL 12 or newer.** Older servers are refused by name. The live
  test passed against 12 and 18.
- **Function identity.** The identity and the file name use the input
  argument types (`oidvectortypes`). A function PostgreSQL made as a part of
  another object, such as the constructors of a range type, is not copied.
- **Rename and move.** The state is keyed by the identity, so a renamed
  object is a new object and a removal in one run. A move is the same
  identity with another file, which happens when a name collision is
  resolved differently; an object whose file name is still held by another
  object's file waits until that object has moved in the same run.
- **A link among the generated directories** fails the objects that would
  go through it and lets the run go on; only the managed folder itself is a
  refusal of the whole run. A directory left empty by a removal is removed.
- **The cap note of `--samples`** is on standard error and in the text
  summary; the JSON document keeps the keys of the specification.
- **The setup document's `folder`** is `db.folder` when it is set, else the
  `Database` folder of the active workspace, else empty.
- **The live test** runs with `IDXR_LIVE_POSTGRES=1` and takes the server
  from the `IDXR_DB_*` variables the tool itself reads (`make live-postgres`).

## Archive order

This change must be archived before `corpus-contents` and `google-drive-pdfs`.
Both of those changes were written against the main `headless-commands` and
`corpus-indexing` specs as they were before this change, and each modifies
requirements this change also modifies. After this change archives, rebase
`corpus-contents`'s `headless-commands` delta and `google-drive-pdfs`'s
`corpus-indexing` delta on the new main spec, so `db`, `contents`, `Database`,
and `Drive PDFs` all survive.

## Migration Plan

None. The feature is additive: the `db` section is optional, the folder is
created on the first sync, and an installation without it behaves as before.
A rollback is deleting the `Database` folder (or `db.folder`) and the `db`
section, and removing the keyring entry.

## Open Questions

- Other database engines, read-only replica selection, and automatic secret
  redaction are deferred.
- Whether to describe other object kinds such as aggregates, operators,
  sequences, and foreign tables is deferred.
- A `db remove` or logout command is deferred.
