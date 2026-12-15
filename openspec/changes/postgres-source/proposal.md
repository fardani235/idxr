# Proposal

## Why

A person keeps the schema of an application in PostgreSQL. A question about a
table, a view, a function, or a type can be cited beside a note only if the
schema is also written down as text that idxr can index. The database is the
source of truth, so a local, searchable copy of its schema lets a question cite
a table or a function the same way it cites a note. Nothing in idxr reads a
PostgreSQL database today.

## What Changes

- Add `idxr db setup`, `idxr db sync`, and `idxr db status`.
- Setup takes the host, port, database, user, and sslmode, verifies them by
  connecting in a read-only transaction, writes them to the configuration, and
  stores the password in the keyring. `IDXR_DB_PASSWORD` serves a headless run.
- Sync reads the PostgreSQL catalog in one read-only transaction and writes one
  Markdown file per object into a managed `Database` folder inside the indexed
  folder, or into an absolute folder that `db.folder` names.
- Copy every non-system schema: ordinary and partitioned-parent tables, views,
  materialized views, functions, procedures, types, triggers, and extensions.
  Skip extension-owned objects, child partitions, and system schemas. List
  extensions under `extensions/`.
- Use the layout `Database/<schema>/{tables,views,functions,types}` plus
  `extensions/`. Materialized views are under `views/`, and triggers are in
  their relation's file. Each file starts with the object's kind, schema, name,
  and database, then the catalog details.
- Include columns, defaults, constraints, indexes, comments, and triggers for a
  relation; the definition and columns for a view; the signature, language,
  volatility, and body for a function or procedure, with a long body capped and
  noted; and the definition for a type.
- A hidden state database in the managed folder records each object's identity,
  kind, schema, name, file, content hash, catalog object id, status, and error,
  plus the connection identity, the last sync, and the last error. The next
  sync is incremental, and a removal is limited to a recorded file after a
  complete catalog read.
- `db sync --dry-run` reports the additions, updates, and removals and writes
  nothing.
- `db sync --samples N` is off by default and copies up to N rows from every
  table, with N at most 5. Rows are ordered by the primary key or in table
  order, cells are cut short, and binary values are shown as a byte count. A
  table the role cannot read is skipped and reported without stopping the run.
- The managed `Database` folder is a third managed-source exception to "idxr
  writes nothing inside the indexed folder"; the indexer reads the Markdown and
  skips the hidden state.
- Setup warns that function bodies, defaults, and comments can contain secrets,
  that sampled rows are copied into the indexed folder and can reach a remote
  model, and that a read-only transaction and a read-only database role are
  recommended.

## Capabilities

### New Capabilities

- `postgres-source`: the connection setup and password source, the read-only
  catalog read, the objects copied, the file form and file names, incremental
  sync, sample rows, removal rules, the managed folder and state, the database
  binding, the commands, the JSON forms, and the warnings.

### Modified Capabilities

- `configuration`: a `db` section for host, port, database, user, sslmode, and
  folder; the keyring entry and `IDXR_DB_PASSWORD` for the password; the
  environment variables and flags; and the validation of the connection and the
  folder.
- `headless-commands`: `db` joins the non-interactive entry points; its flags,
  its JSON form, and its exit status; the managed-source folder exception and
  the egress sentence.
- `corpus-indexing`: the managed-source exception now covers the `Database`
  folder beside `Web` and `Google Docs`.

## Impact

- A new `internal/pgsource` package: the connection, the read-only catalog
  queries, the Markdown rendering, the managed folder and state, the sync, and
  the samples.
- `cmd/idxr/db.go`: the three subcommands, their help and JSON, and `dispatch`
  gains `db`.
- `internal/config`: the `db` section, validation, the `config` output, and the
  `config set` flags for its values.
- `internal/session`: the folder checks for the `Database` managed folder and
  an outside `db.folder`.
- The indexer needs no change: it reads the generated Markdown and skips hidden
  entries.
- A new dependency, `github.com/jackc/pgx/v5`, which is pure Go, so
  `CGO_ENABLED=0` still builds a static binary.
- The README section on sources, the command list, the storage table, and
  `idxr db --help`.
- Tests for the catalog queries, the rendering, the file names, the state, the
  incremental sync, the samples, removals, the dry run, and the commands.
