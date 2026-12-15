# Spec Delta

## ADDED Requirements

### Requirement: The database connection can be set

The configuration SHALL accept a `db` section with a host, port, database,
user, sslmode, and folder. All SHALL be reachable with `--db-host`,
`--db-port`, `--db-database`, `--db-user`, `--db-sslmode`, and `--db-folder`
and with `IDXR_DB_HOST`, `IDXR_DB_PORT`, `IDXR_DB_DATABASE`, `IDXR_DB_USER`,
`IDXR_DB_SSLMODE`, and `IDXR_DB_FOLDER`, shown by `idxr config`, and written by
`idxr config set` and `idxr db setup`. The password SHALL be in the keyring or
`IDXR_DB_PASSWORD`, never in the file.

#### Scenario: The database settings are shown

- **WHEN** `idxr config` runs
- **THEN** it shows the host, port, database, user, sslmode, and folder, or says
  they are not set

#### Scenario: The settings are written

- **WHEN** `idxr config set --db-host localhost --db-database app --db-user app` runs
- **THEN** the file holds those values, the port is 5432, the sslmode is
  `prefer`, and the next read uses them

#### Scenario: The defaults are filled

- **WHEN** the port or the sslmode is empty
- **THEN** the effective settings use port 5432 and sslmode `prefer`

#### Scenario: The password is not in the file

- **WHEN** `db setup` completes
- **THEN** the connection values are written to the file and the password is in
  the keyring or the environment, never in the file

#### Scenario: The flags do not complete setup

- **WHEN** `idxr config set --db-host localhost --db-database app --db-user app` runs
- **THEN** the connection is stored, and `db sync` exits 1 and names
  `idxr db setup`

### Requirement: The database folder

An empty `db.folder` SHALL mean `<selected workspace>/Database`. A folder the
user names SHALL be absolute after `~` expansion and SHALL be a folder of its
own: not the file system root, the home directory or a folder that holds it,
any workspace folder or the run folder or a folder inside or holding one, nor
inside or holding the cache or configuration directory. It may not exist yet;
the first sync creates it.

#### Scenario: The default is used

- **WHEN** `db.folder` is empty
- **THEN** the files are written to `<workspace>/Database`

#### Scenario: A home path is expanded

- **WHEN** `db.folder` is `~/db-schema`
- **THEN** it is stored as the absolute path under the home directory

#### Scenario: A folder outside the workspace

- **WHEN** `db.folder` names an absolute folder of its own
- **THEN** it is accepted and used for the files

#### Scenario: The folder overlaps the notes folder

- **WHEN** `db.folder` is a workspace's folder, the run folder, or is inside or
  contains one
- **THEN** the setting is rejected, and the problem names both folders

#### Scenario: The folder is the home directory or the root

- **WHEN** `db.folder` is the root, the home directory, or a folder that holds it
- **THEN** the setting is rejected, and the problem names the folder

#### Scenario: The folder is inside the cache or configuration directory

- **WHEN** `db.folder` is inside the tool's cache or configuration directory
- **THEN** the setting is rejected, and the problem names the directory

#### Scenario: The folder contains idxr's own directory

- **WHEN** `db.folder` contains the cache or configuration directory
- **THEN** the setting is rejected, and the problem names the directory

#### Scenario: The folder may not exist yet

- **WHEN** `db.folder` is absolute but does not exist
- **THEN** the setting is accepted, and the folder is created on the first sync

### Requirement: An unusable database setting is rejected

Host, database, and user SHALL be single-line names and SHALL be required
together: a section with none of them SHALL be accepted as not set, and a
section with only some SHALL be rejected naming the missing value. A port SHALL
be a number from 1 to 65535. An sslmode SHALL be `disable`, `allow`, `prefer`,
`require`, `verify-ca`, or `verify-full`, or empty for `prefer`. Validation
SHALL NOT read the keyring or connect to the server.

#### Scenario: A missing value of the connection

- **WHEN** the section holds a host but no database or user, or another partial
  combination
- **THEN** the configuration is rejected, and the problem names the missing
  value

#### Scenario: A bad port

- **WHEN** the port is 0, above 65535, or not a number
- **THEN** the configuration is rejected, and the problem names the port

#### Scenario: A bad sslmode

- **WHEN** the sslmode is not one of the six values
- **THEN** the configuration is rejected, and the problem names sslmode

#### Scenario: A name with a line break

- **WHEN** the host, database, or user holds a line break or a control character
- **THEN** the configuration is rejected, and the problem names the setting

#### Scenario: Database is not set

- **WHEN** the file has no `db` section, or its connection values are empty
- **THEN** the configuration is accepted, and `db sync` says setup is needed

#### Scenario: Validation without the keyring

- **WHEN** `idxr config` validates a complete `db` section
- **THEN** it does not read the keyring or connect to the server

### Requirement: The mail and database folders do not overlap

The mail folder and a user-set `db.folder` SHALL be folders of their own
relative to each other: neither SHALL be the other, be inside it, or contain
it. The rule SHALL be checked wherever either folder is validated: setup, sync,
`idxr config`, `config set`, and adding a workspace.

#### Scenario: The same folder

- **WHEN** `db.folder` is set to the mail folder
- **THEN** the configuration is rejected, and the problem names both folders

#### Scenario: One folder inside the other

- **WHEN** `db.folder` is inside the mail folder, or the mail folder is inside
  `db.folder`
- **THEN** the configuration is rejected, and the problem names both folders
