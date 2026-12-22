# configuration Specification

## Purpose

Defines the configuration file, its version and migration, the effective
settings built from defaults, file, environment, and flags, and the command
that shows, validates, and writes the file without a terminal.

## Requirements
### Requirement: The configuration file has a version

The configuration file SHALL record a version. A file without one SHALL be
migrated when it is read; a file written by a newer build SHALL be refused,
with its version named; every write SHALL record the current version and keep
keys this build does not know. A file from an earlier version that holds a
folder SHALL be migrated to one workspace named `default` for that folder; a
file with no folder becomes an empty list.

#### Scenario: An old file is migrated

- **WHEN** a file without a version is read
- **THEN** it is usable, and the next write records the current version and
  keeps every unknown key it held

#### Scenario: A newer file is refused

- **WHEN** the file records a version newer than this build knows
- **THEN** the tool refuses it, names the version, and writes nothing

#### Scenario: Unknown keys survive a write

- **WHEN** the file holds a key this build does not know and the file is
  written again
- **THEN** that key is still there, with the same value

#### Scenario: A single folder becomes a workspace

- **WHEN** a version 1 file that names a folder is read and then written
- **THEN** the file records version 2 with one workspace named `default` for
  that folder, that workspace is active, and the top-level `folder` key is
  gone

#### Scenario: A folder that is not a string

- **WHEN** a version 1 file holds a `folder` that is neither a string nor null
- **THEN** the file is refused and the value is named

#### Scenario: An earlier file with no folder

- **WHEN** an earlier file holds no folder, or an empty one
- **THEN** it is migrated to an empty workspace list

#### Scenario: A file with a list and a folder

- **WHEN** a version 1 file holds both a `workspaces` list and a `folder`
- **THEN** the list is kept and the `folder` key is dropped

### Requirement: Effective settings

The config command and non-interactive commands SHALL build settings from
defaults, the file, environment variables, and flags. The file layer SHALL
include selected workspace overrides after global values. `IDXR_WORKSPACE` or
`--workspace` SHALL select a workspace's folder; `IDXR_FOLDER` or `--folder`
is used for the run, not written, except `contents` and `related`, which use
the workspace folder, refuse `--folder`, and ignore `IDXR_FOLDER`. Showing or
validating them SHALL NOT write the file.

#### Scenario: The environment overrides the file

- **WHEN** an environment variable names a folder and the file names another
- **THEN** the effective settings use the environment's folder, it wins over a
  workspace, and the file is unchanged

#### Scenario: A flag overrides the environment

- **WHEN** a flag and an environment variable set the same value
- **THEN** the effective settings use the flag

#### Scenario: The workspace variable selects a folder

- **WHEN** `IDXR_WORKSPACE` names a workspace
- **THEN** the effective settings use that workspace's folder and leave the
  active workspace as it is

#### Scenario: A workspace override is part of the file layer

- **WHEN** the selected workspace sets a search or OCR override and no
  environment variable or flag overrides it
- **THEN** the effective settings use the workspace's value

#### Scenario: The contents command uses the workspace

- **WHEN** `idxr contents` runs with `IDXR_FOLDER` set and no `--workspace`
- **THEN** the selected workspace's index is printed and the folder variable is
  ignored

#### Scenario: The related command uses the workspace

- **WHEN** `idxr related` runs with `IDXR_FOLDER` set and no `--workspace`
- **THEN** the selected workspace's index is queried, its effective floor is
  used, and the folder variable is ignored

#### Scenario: Showing changes nothing

- **WHEN** the settings are shown
- **THEN** the file's content and modification time are unchanged

### Requirement: The config command

`idxr config` SHALL print the effective settings and validate them: exit 0
when they are usable, 1 when they are not, and 2 on a usage error.
`config.folder` SHALL be the folder the settings use: the selected workspace's
folder, or the folder given for one run.

#### Scenario: The text form lists the workspaces

- **WHEN** `idxr config` runs
- **THEN** it lists every workspace, marks the file's active one, and marks the
  selected one when it differs

#### Scenario: Usable settings

- **WHEN** the selected workspace's folder exists and every value is valid
- **THEN** the settings are printed, `ok` is true, and the status is 0

#### Scenario: Unusable settings

- **WHEN** the selected workspace's folder is missing or a value is invalid
- **THEN** the problem is printed, `ok` is false, and the status is 1

#### Scenario: The document for a script

- **WHEN** `idxr config --json` runs
- **THEN** standard output holds one document with `version`, `command`, `ok`,
  `path`, `written`, `config`, `problems`, `warning`, and `error`, the workspace
  list and active name inside `config`, and nothing else

#### Scenario: Another workspace is shown

- **WHEN** `--workspace` names a workspace
- **THEN** its folder and its effective settings are shown, the file's active
  workspace is still marked, and the file is unchanged

#### Scenario: A folder for one run is shown

- **WHEN** `--folder` names a folder
- **THEN** `config.folder` is that folder and the file is unchanged

#### Scenario: A folder suppresses a workspace override in config

- **WHEN** `config` is given `--workspace work --folder /tmp`, or `--workspace
  work` with `IDXR_FOLDER` set
- **THEN** `config.folder` is the folder override, effective search and OCR
  values are global, and the stored work overrides remain in the file

#### Scenario: Another workspace's folder is missing

- **WHEN** a workspace other than the selected one names a missing folder
- **THEN** that folder is a problem and the status is 1

#### Scenario: There is no workspace

- **WHEN** the file holds no workspace
- **THEN** the problem names the setup screen and the status is 1

### Requirement: The config set command

`idxr config set` SHALL write the configuration from flags and the environment
over the current file. It SHALL preserve workspace overrides, write atomically
with mode 0600, keep unknown keys, record the version, and refuse an
invalid result, an unusable folder, a folder holding the cache or
configuration directory, or a folder another workspace names, leaving the file
unchanged. `--folder` SHALL set the folder of the `--workspace` workspace, or
of the active workspace when none is named.

#### Scenario: A file is written

- **WHEN** `config set` names a valid folder and values
- **THEN** the file holds them with the current version, mode 0600, and its
  unknown keys

#### Scenario: An invalid set writes nothing

- **WHEN** `config set` names a folder that does not exist
- **THEN** the status is 1 and the file is unchanged

#### Scenario: A folder that holds the cache is refused

- **WHEN** the folder contains idxr's cache or configuration directory
- **THEN** the command refuses and names the folder

#### Scenario: A fresh file gets a first workspace

- **WHEN** `config set --folder` runs while the file holds no workspace
- **THEN** one workspace named `default` is created with that folder and is
  active

#### Scenario: The active workspace's folder changes

- **WHEN** `config set --folder` runs while a workspace is active
- **THEN** that workspace's folder changes, its name stays, its overrides stay,
  and the active workspace is unchanged

#### Scenario: Another workspace is written

- **WHEN** `config set --workspace work --folder` runs
- **THEN** the work workspace's folder changes, its overrides stay, and the
  active workspace stays as it was

#### Scenario: The environment is written

- **WHEN** `IDXR_WORKSPACE` and `IDXR_FOLDER` are set for `config set`
- **THEN** that workspace's folder is written, its overrides stay, and the
  active workspace stays as it was

#### Scenario: Global flags do not flatten overrides

- **WHEN** `config set --workspace work --tokenizer trigram` runs while work
  overrides another search key
- **THEN** only the global tokenizer changes and work's overrides remain

#### Scenario: A folder another workspace names is refused

- **WHEN** `--folder` names a folder that another workspace already names
- **THEN** the status is 1 and the file is unchanged

### Requirement: The config command does not confirm sending

The config command SHALL NOT record that a remote configuration was
confirmed. The non-interactive commands SHALL keep refusing to send until the
setup screen confirmed the folder, and `config set` SHALL say so.

#### Scenario: A remote configuration is written

- **WHEN** `config set` chooses a remote backend
- **THEN** the file holds it and the command says the setup screen must
  confirm the folder before anything is sent

#### Scenario: The commands still refuse

- **WHEN** `index` runs on a folder the setup screen never confirmed
- **THEN** it refuses with the setup hint and sends nothing

### Requirement: Validation contacts nothing

Validation SHALL NOT contact a model service, read the keyring, or send
anything. It SHALL check the stored values, the URLs, the settings, and the
folder.

#### Scenario: A remote configuration with no key

- **WHEN** the settings name a remote endpoint and no key is present
- **THEN** validation reports what it can without a request to the endpoint
  and without reading the keyring

### Requirement: The model context can be set

The configuration SHALL accept `chat.context_tokens`, a whole number of tokens
where 0 means automatic. It SHALL be reachable with `--context-tokens` and
`IDXR_CONTEXT_TOKENS`, shown by `idxr config`, and written by `idxr config set`,
like the other settings.

#### Scenario: The setting is shown

- **WHEN** `idxr config` runs
- **THEN** it shows the chat context window, and that 0 means automatic

#### Scenario: The setting is written

- **WHEN** `idxr config set --context-tokens 32768` runs
- **THEN** the file records the number, and the next read uses it

#### Scenario: An unusable value

- **WHEN** the setting is negative
- **THEN** the configuration is rejected, and the problem names the setting

### Requirement: The mail account can be set

The configuration SHALL accept a `mail` section with an account address and an
output folder. Both SHALL be reachable with `--mail-address` and `--mail-folder`
and with `IDXR_MAIL_ADDRESS` and `IDXR_MAIL_FOLDER`, shown by `idxr config`, and
written by `idxr config set` and `idxr mail setup`.

#### Scenario: The mail settings are shown

- **WHEN** `idxr config` runs
- **THEN** it shows the mail address and the mail folder, and says when the
  folder is the default

#### Scenario: The settings are written

- **WHEN** `idxr config set --mail-address a@example.com --mail-folder /tmp/mail` runs
- **THEN** the file holds both values, and the next read uses them

### Requirement: The default mail folder

An empty mail folder SHALL mean the default: the user data directory on Linux
(`$XDG_DATA_HOME` or `~/.local/share`), `~/Library/Application Support` on
macOS, or the user configuration directory on Windows, under
`idxr/mail/<address>`. The default SHALL be accepted even when the
configuration directory is its parent. A `~` in the folder SHALL be expanded
and stored as an absolute path.

#### Scenario: The default is used

- **WHEN** the mail folder is empty
- **THEN** the sync uses the default directory for the address

#### Scenario: The default is inside the configuration directory

- **WHEN** the operating system puts the default under the configuration
  directory, as macOS and Windows do
- **THEN** the default is accepted and the configuration is not rejected

#### Scenario: A home path is expanded

- **WHEN** the mail folder is `~/mail`
- **THEN** it is stored as the absolute path under the home directory

### Requirement: An unusable mail setting is rejected

An address SHALL be one bare address, without a display name. A folder that the
user names SHALL be absolute after `~` expansion, and SHALL NOT be any
workspace's folder or the folder given for the run, be inside it, or contain
it. It SHALL NOT be inside the tool's cache directory, or inside the tool's
configuration directory unless it is the default mail folder. It SHALL NOT
contain the cache or configuration directory.

#### Scenario: A display name is not an address

- **WHEN** the mail address is `Person <a@example.com>`
- **THEN** the configuration is rejected, and the problem names the setting

#### Scenario: The folder overlaps the notes folder

- **WHEN** the mail folder is a workspace's folder, inside it, or contains it
- **THEN** the configuration is rejected, and the problem names both folders

#### Scenario: The folder is inside the cache

- **WHEN** a folder the user names is inside the tool's cache directory
- **THEN** the configuration is rejected, and the problem names the directory

#### Scenario: The folder is inside the configuration directory

- **WHEN** a folder the user names, other than the default, is inside the
  tool's configuration directory
- **THEN** the configuration is rejected, and the problem names the directory

#### Scenario: The folder contains idxr's own directory

- **WHEN** the mail folder contains the cache or configuration directory
- **THEN** the configuration is rejected, and the problem names the directory

#### Scenario: The folder may not exist yet

- **WHEN** the mail folder is absolute but does not exist
- **THEN** the configuration is accepted, and the folder is created on the
  first sync

### Requirement: The search tokenizer can be set

The configuration SHALL accept `search.tokenizer` with `english`, `unicode`,
or `trigram`; `english` SHALL be the default. It SHALL be reachable with
`--tokenizer` and `IDXR_TOKENIZER`, shown by `idxr config`, and written by
`idxr config set`. An unknown value SHALL be rejected with the setting named.
Changing it SHALL NOT change the folder or the other settings.

#### Scenario: The default is shown

- **WHEN** `idxr config` runs without the setting
- **THEN** it shows `english` as the search tokenizer

#### Scenario: The setting is written

- **WHEN** `idxr config set --tokenizer unicode` runs
- **THEN** the file holds `unicode`, and the next read uses it

#### Scenario: An unknown tokenizer

- **WHEN** the tokenizer is not `english`, `unicode`, or `trigram`
- **THEN** the configuration is rejected, and the problem names the setting

#### Scenario: The other settings are kept

- **WHEN** `idxr config set --tokenizer trigram` runs
- **THEN** the folder, the chat settings, and the embedding settings are
  unchanged

### Requirement: The embedding price can be set

`search.embedding_price_per_million` SHALL accept a number of US dollars per
million tokens, where 0 means the price is not set and is the default. It SHALL
be reachable with `--embed-price` and `IDXR_EMBED_PRICE`, shown by `idxr
config`, and written by `idxr config set`. A negative, non-numeric, or
non-finite value, and a value above 1,000,000, SHALL be rejected with the
setting named.

#### Scenario: The default is shown

- **WHEN** `idxr config` runs without the setting
- **THEN** it shows 0 on the search row, whatever the search mode

#### Scenario: The setting is written

- **WHEN** `idxr config set --embed-price 0.02` runs
- **THEN** the file holds 0.02, and the next read uses it

#### Scenario: An unusable value

- **WHEN** the price is negative or is not a number
- **THEN** the configuration is rejected, and the problem names the setting

#### Scenario: A price no provider charges

- **WHEN** the price is above 1,000,000 US dollars per million tokens
- **THEN** the configuration is rejected, and the problem names the setting
  and the range

#### Scenario: The other settings are kept

- **WHEN** `idxr config set --embed-price 0.13` runs
- **THEN** the folder, the chat settings, and the embedding model are unchanged

### Requirement: Re-ranking can be turned on

`search.rerank` SHALL accept `off` or `on`, with `off` the default. It SHALL
be reachable with `--rerank` and `IDXR_RERANK`, shown by `idxr config`, and
written by `idxr config set`. A value that is neither `off` nor `on` SHALL be
rejected with the setting named.

#### Scenario: The default is off

- **WHEN** `idxr config` runs without the setting
- **THEN** it shows re-ranking as off

#### Scenario: The setting is turned on

- **WHEN** `idxr config set --rerank on` runs
- **THEN** the file holds `on`, and the next question re-ranks

#### Scenario: An unknown value

- **WHEN** the setting is neither `off` nor `on`
- **THEN** the configuration is rejected, and the problem names the setting

#### Scenario: The other settings are kept

- **WHEN** `idxr config set --rerank on` runs
- **THEN** the folder, the chat settings, and the search settings are
  unchanged

### Requirement: The configuration holds named workspaces

The configuration SHALL hold an ordered list of workspaces, each with a name
and an absolute folder, and SHALL name the active workspace when the list is
not empty. A name SHALL be 1 to 64 characters of ASCII letters, digits, `.`,
`_`, or `-`, SHALL start with a letter or digit, and SHALL be unique ignoring
case. Two workspaces SHALL NOT name the same folder after cleaning. An active
name that is not in the list SHALL be read as the first workspace.

#### Scenario: A first workspace is saved

- **WHEN** the setup screen saves a folder on a machine with no workspace
- **THEN** the list holds one workspace named `default` with the resolved
  folder, and that workspace is active

#### Scenario: A duplicate name is refused

- **WHEN** a workspace is added with a name that differs only in case from an
  existing one
- **THEN** the change is refused and the configuration file is unchanged

#### Scenario: Two workspaces name one folder

- **WHEN** a workspace is added with a folder another workspace already names
- **THEN** the change is refused and the folder is named

#### Scenario: A folder is not absolute

- **WHEN** a workspace's folder is relative or starts with `~`
- **THEN** the configuration is refused and the folder is named

#### Scenario: The active name is not in the list

- **WHEN** the file names an active workspace that the list does not hold
- **THEN** the first workspace is used

#### Scenario: A workspace holds optional overrides

- **WHEN** a workspace entry includes optional `search` or `ocr` overrides
- **THEN** the workspace is valid and keeps those override objects

#### Scenario: The list is empty

- **WHEN** the list is empty and no folder is given
- **THEN** `config` reports a problem naming the setup screen and `index` and
  `ask` refuse with the setup hint

### Requirement: The interface motion can be set

The configuration SHALL accept a `tui.motion` value of `full`, `subtle`, or
`off`, read from the file only, and SHALL read an absent value as `full`. Any
other value SHALL be refused, with the setting named. The `config` command
SHALL show the effective level. The setting SHALL change only the screen.

#### Scenario: The default

- **WHEN** the file has no `tui.motion`
- **THEN** `idxr config` shows `full`, and the chat uses full motion

#### Scenario: Subtle

- **WHEN** the value is `subtle`
- **THEN** only the waiting line moves

#### Scenario: Off

- **WHEN** the value is `off`
- **THEN** no animation is drawn

#### Scenario: An unusable value

- **WHEN** the value is `fast`
- **THEN** the configuration is refused and the problem names the setting

### Requirement: The relevance floor can be set

`search.min_cosine` SHALL accept a number from 0 to 1, where 0 means the floor
follows the embedding model and is the default. It SHALL be reachable with
`--min-cosine` and `IDXR_MIN_COSINE`, shown by `idxr config`, and written by
`idxr config set`. A negative, non-numeric, or above-one value SHALL be rejected
with the setting named.

#### Scenario: The default is shown

- **WHEN** `idxr config` runs without the setting
- **THEN** it shows 0 as the relevance floor, meaning automatic

#### Scenario: The setting is written

- **WHEN** `idxr config set --min-cosine 0.35` runs
- **THEN** the file holds 0.35, and the next question uses it

#### Scenario: An unusable value

- **WHEN** the value is negative or is not a number
- **THEN** the configuration is rejected, and the problem names the setting

#### Scenario: A value above one

- **WHEN** the value is above 1
- **THEN** the configuration is rejected, and the problem names the setting and
  the range

#### Scenario: The other settings are kept

- **WHEN** `idxr config set --min-cosine 0.4` runs
- **THEN** the folder, the chat settings, and the other search settings are
  unchanged

### Requirement: The cache command reads no settings

`idxr cache` SHALL run without reading the configuration file. It SHALL use the
cache directory and no workspace. The other non-interactive commands keep the
effective-settings rule.

#### Scenario: The cache with no configuration

- **WHEN** `cache list` runs with no configuration file
- **THEN** it reports the cache entries and exits 0

#### Scenario: The cache writes no settings

- **WHEN** a cache command runs
- **THEN** no configuration file is read or written

### Requirement: The Google account can be set

The configuration SHALL accept a `google` section with a client ID and an
account. Both SHALL be reachable with `--google-client-id` and
`--google-account` and with `IDXR_GOOGLE_CLIENT_ID` and `IDXR_GOOGLE_ACCOUNT`,
shown by `idxr config`, and written by `idxr config set` and `idxr google
setup`. The client secret and the refresh token SHALL be kept in the operating
system keyring, never in the file.

#### Scenario: The Google settings are shown

- **WHEN** `idxr config` runs
- **THEN** it shows the client ID and the account, or says they are not set

#### Scenario: The settings are written

- **WHEN** `idxr config set --google-client-id ID --google-account a@example.com` runs
- **THEN** the file holds both values, and the next read uses them

#### Scenario: The secret is not in the file

- **WHEN** `google setup` completes
- **THEN** the client ID and account are written to the file, and the client
  secret and refresh token are in the keyring

#### Scenario: The flags do not complete setup

- **WHEN** `idxr config set --google-client-id ID --google-account a@example.com` runs
- **THEN** the public values are stored, and `google sync` still asks for
  `idxr google setup`

### Requirement: An unusable Google setting is rejected

A client ID SHALL end in `.apps.googleusercontent.com`. An account SHALL be one
bare email address, without a display name. A configuration with no `google`
section, or with both values empty, SHALL be accepted as not set. A section
with only one of the pair SHALL be rejected. Validation SHALL NOT read the
keyring.

#### Scenario: A malformed client ID

- **WHEN** the client ID does not end in `.apps.googleusercontent.com`
- **THEN** the configuration is rejected, and the problem names the setting

#### Scenario: A display name is not an account

- **WHEN** the account is `Person <a@example.com>`
- **THEN** the configuration is rejected, and the problem names the setting

#### Scenario: One of the pair

- **WHEN** the section holds a client ID but no account, or the reverse
- **THEN** the configuration is rejected, and the problem names the missing
  value

#### Scenario: Google is not set

- **WHEN** the file has no `google` section
- **THEN** the configuration is accepted, and `google sync` says setup is
  needed

#### Scenario: Validation without the keyring

- **WHEN** `idxr config` validates a complete Google section
- **THEN** it does not read the keyring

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

### Requirement: The redaction allowlist can be set

The configuration SHALL accept an optional `redaction` section with an `allow`
list of regular-expression strings. Absent, null, an empty section, or an empty
list mean no patterns. Each entry SHALL be a non-empty string of at most 256
bytes, and the list SHALL hold at most 100 valid Go regular expressions.
Invalid shapes or values SHALL be refused naming `redaction.allow`, without
quoting the rejected pattern. `config set` SHALL keep the section.

#### Scenario: No allowlist

- **WHEN** the file has no `redaction` section, has a null section, or has an
  empty section or list
- **THEN** the configuration is valid and no value is allowlisted

#### Scenario: Valid patterns

- **WHEN** the file lists regular expressions in `redaction.allow`
- **THEN** the configuration is valid and the list is kept

#### Scenario: A wrong JSON shape

- **WHEN** `redaction` is not an object, `allow` is not a list, or an entry is
  not a string
- **THEN** the file is refused with a message naming `redaction.allow`

#### Scenario: An invalid pattern

- **WHEN** an entry is empty, longer than 256 bytes, or not a valid Go regular
  expression
- **THEN** the file is refused naming `redaction.allow`, without quoting the
  pattern

#### Scenario: Too many patterns

- **WHEN** the list holds more than 100 entries
- **THEN** the file is refused with an error naming `redaction.allow`

#### Scenario: Another setting is written

- **WHEN** `config set` changes an unrelated setting
- **THEN** the `redaction` section is kept unchanged

### Requirement: The config command shows the allowlist

`idxr config` SHALL show the effective allowlist on a `redaction` line: `allow
none (default)` when empty, `allow 1 pattern` for one, and `allow N patterns`
for more. Its configuration JSON document SHALL include the `redaction` object
with its `allow` list when the file sets a non-null section, and omit the object
otherwise.

#### Scenario: A configured allowlist

- **WHEN** the file holds two allowlist patterns
- **THEN** the text form shows `allow 2 patterns` and the JSON document carries
  the two patterns

#### Scenario: One pattern

- **WHEN** the file holds one allowlist pattern
- **THEN** the text form shows `allow 1 pattern`

#### Scenario: An absent or empty allowlist

- **WHEN** the effective allowlist is empty
- **THEN** the text form shows `allow none (default)`

#### Scenario: An absent section in JSON

- **WHEN** the file has no `redaction` section or it is null
- **THEN** the configuration JSON document holds no redaction key

### Requirement: An invalid allowlist fails like another invalid setting

A file whose `redaction.allow` is invalid SHALL fail to load like any other
invalid configuration. `idxr config` SHALL exit 1 and name `redaction.allow` in
the error; with `--json` the document SHALL set `error`, hold `config` null,
and hold an empty `problems` list.

#### Scenario: An invalid allowlist is reported

- **WHEN** `idxr config` reads a file with an invalid allowlist pattern
- **THEN** it exits 1 naming `redaction.allow`, and its JSON document has
  `error`, `config` null, and `problems` empty

### Requirement: The OCR language can be set

An optional `ocr.language` string SHALL hold up to eight `+`-separated
tesseract names: each 1 to 32 ASCII letters, digits, underscores, dashes, or
slashes, starting with a letter or digit, at most 64 bytes total. Absent, null, `{}`, or `""` means `eng`.
`IDXR_OCR_LANGUAGE` and `--ocr-language` set it; an empty or whitespace-only
flag clears it, and `config set` without OCR input keeps it. Invalid shapes or
values are refused naming `ocr.language` with a single-line bounded error.

#### Scenario: Default language

- **WHEN** the file has no `ocr` section, a null section, an empty object, or
  an empty `language` value, and no OCR flag or variable is given
- **THEN** the configuration is valid and the effective OCR language is `eng`

#### Scenario: A valid language list

- **WHEN** the file sets `"ocr": {"language": "ind+eng"}` or
  `"ocr": {"language": "script/Latin+eng"}`
- **THEN** the configuration is valid and the effective OCR language has that
  value

#### Scenario: The setting is given by variable

- **WHEN** `IDXR_OCR_LANGUAGE=ind` is given without `--ocr-language`
- **THEN** the effective OCR language is `ind`

#### Scenario: The setting is given by flag

- **WHEN** `--ocr-language ind+eng` is given
- **THEN** the effective OCR language is `ind+eng` and the flag overrides a
  variable

#### Scenario: Empty or whitespace flag clears the setting

- **WHEN** `--ocr-language` is given as `""` or only whitespace
- **THEN** the `ocr` section is cleared and the effective language returns to
  `eng`

#### Scenario: Another setting is written

- **WHEN** `config set` changes an unrelated setting and gives no OCR flag or
  variable
- **THEN** the `ocr` section is kept unchanged

#### Scenario: A wrong JSON shape

- **WHEN** `ocr` is not an object, or `language` is not a string including
  `null`
- **THEN** the file is refused with a message naming `ocr.language`

#### Scenario: An invalid language value

- **WHEN** `language` has an empty `+` part, a leading, trailing, or doubled
  slash, an empty slash segment, a name not starting with a letter or digit,
  whitespace or a control character, an invalid character, a name longer than
  32 bytes, more than eight names, or exceeds 64 bytes
- **THEN** the value is refused naming `ocr.language` without putting a raw
  control character or an unbounded value in the error

### Requirement: The config command shows the OCR language

`idxr config` SHALL show the effective OCR language on an `ocr` row as
`language <value>`, marked `(default)` when the effective setting is absent or
empty. Its configuration JSON document SHALL carry the `ocr` object with its
`language` when the effective configuration has a non-null section and omit
`ocr` otherwise. The row SHALL keep an invalid overlaid value single-line and
bounded.

#### Scenario: A configured language

- **WHEN** the file sets `ocr.language` to `ind+eng` and no overlay changes it
- **THEN** the text form shows `language ind+eng` on the `ocr` row and the
  JSON document carries `"ocr": {"language": "ind+eng"}`

#### Scenario: The default language

- **WHEN** the effective configuration has no `ocr` section or an empty
  value
- **THEN** the text form shows `language eng (default)` on the `ocr` row

#### Scenario: A language from a flag or variable

- **WHEN** `--ocr-language ind` or `IDXR_OCR_LANGUAGE=ind` is given
- **THEN** the text form shows `language ind` on the `ocr` row without
  `(default)`, and the JSON document carries `"ocr": {"language": "ind"}`

#### Scenario: An empty section in JSON

- **WHEN** the effective configuration holds `{"ocr": {}}` or
  `{"ocr": {"language": ""}}`
- **THEN** the text form shows `language eng (default)` and the JSON document
  carries `"ocr": {"language": ""}`

#### Scenario: No OCR section in JSON

- **WHEN** the effective configuration has no non-null `ocr` section
- **THEN** the configuration JSON document holds no `ocr` key

#### Scenario: A long invalid value is bounded in output

- **WHEN** `--ocr-language` gives an invalid value longer than one line or
  with a control character
- **THEN** the error and the text-form `ocr` row are single-line and bounded,
  and neither contains the whole invalid value or a raw control character

### Requirement: An invalid OCR language fails like another invalid setting

A file whose `ocr.language` is invalid SHALL fail to load like any other
invalid configuration. `idxr config` SHALL exit 1 and name `ocr.language` in
the error; with `--json` the document SHALL set `error`, hold `config` null,
and hold an empty `problems` list. A flag or variable that gives an invalid
value SHALL be refused naming the setting and the flag or variable.

#### Scenario: An invalid file value is reported

- **WHEN** `idxr config` reads a file with an invalid `ocr.language`
- **THEN** it exits 1 naming `ocr.language`, and its JSON document has
  `error`, `config` null, and `problems` empty

#### Scenario: An invalid flag or variable is reported

- **WHEN** `idxr config --ocr-language 'eng+'` or
  `IDXR_OCR_LANGUAGE='eng+' idxr config` runs
- **THEN** the command fails naming `ocr.language` and the flag or variable
  that gave it, and writes no file

### Requirement: Per-workspace search and OCR overrides

A workspace SHALL accept optional `search` and `ocr` objects. `search` SHALL
accept `mode`, `embedding_backend`, `embedding_model`,
`remote_embedding_model`, `tokenizer`, `rerank`, `min_cosine`, and
`embedding_price_per_million`; `ocr` SHALL accept `language`. Absent, empty,
or empty-string values SHALL inherit. Explicit values SHALL override,
including `0` and `off`. Null sections and keys SHALL be refused. Keys SHALL
match ignoring case; known keys save lowercase, unknown keys keep spelling.

#### Scenario: Workspace overrides are read

- **WHEN** a workspace entry sets `search.mode` to `hybrid`, `search.tokenizer`
  to `unicode`, and `ocr.language` to `ind+eng`
- **THEN** the configuration loads with those stored workspace overrides

#### Scenario: Absent and empty values inherit

- **WHEN** a workspace override omits a key, gives an empty object, or gives an
  empty string
- **THEN** that key inherits the global setting

#### Scenario: Null values are refused

- **WHEN** a workspace sets `search` or `ocr` to null, or sets a key inside
  either object to null
- **THEN** the configuration is refused naming the workspace and setting

#### Scenario: Explicit zero and off override

- **WHEN** the global `search.min_cosine` is 0.35, `search.rerank` is `on`, and
  `search.embedding_price_per_million` is 0.1, and a workspace sets
  `min_cosine` to 0, `rerank` to `off`, and `embedding_price_per_million` to 0
- **THEN** that workspace uses the automatic floor, re-ranking off, and price 0

#### Scenario: Explicit on overrides global off

- **WHEN** the global `search.rerank` is `off` and a workspace sets `rerank` to
  `on`
- **THEN** that workspace uses re-ranking on

#### Scenario: Removing a key clears an override

- **WHEN** a workspace override key is removed from the file
- **THEN** that setting inherits the global value again

#### Scenario: Unknown keys are preserved with their spelling

- **WHEN** a workspace override holds a key this build does not know and the
  configuration is saved
- **THEN** that key keeps its original spelling and remains in the workspace
  entry

#### Scenario: Keys are matched ignoring case

- **WHEN** a workspace override spells a known key in another letter case
- **THEN** it is read as that key and saved under the canonical lowercase key

#### Scenario: Duplicate case spellings are refused

- **WHEN** one workspace override object holds two spellings of a known key
  that differ only in case
- **THEN** the configuration is refused naming the workspace and setting

#### Scenario: Saved form drops empty values and empty objects

- **WHEN** a workspace entry has an empty-string override key or an empty
  `search` or `ocr` object and the configuration is saved
- **THEN** the empty key and empty object are omitted from the saved file and
  JSON documents

#### Scenario: Configuration version is unchanged

- **WHEN** a configuration with workspace overrides is saved
- **THEN** the file keeps version 2 and workspaces without overrides load as
  before

### Requirement: Per-workspace override validation

Each workspace override SHALL be validated by the same rules as the
corresponding global setting. Wrong shapes, null sections or keys, duplicate
case spellings, whitespace-only strings, invalid model names, and invalid
values SHALL refuse the configuration and name the workspace and setting in a
safe, single-line, bounded message. An invalid override in any workspace,
selected or not, SHALL refuse loading. Unknown keys SHALL be ignored by
validation and preserved on save.

#### Scenario: Invalid workspace override

- **WHEN** a workspace entry sets an unknown tokenizer, search mode, embedding
  backend, re-ranking value, out-of-range floor or price, invalid model name,
  or invalid OCR language
- **THEN** loading or validating the configuration fails naming the workspace
  and setting, and no model or keyring is contacted

#### Scenario: Wrong override shape

- **WHEN** `search` or `ocr` is not an object, or a string key is given a
  number, array, boolean, or object, or a numeric key is given a string, array,
  or object
- **THEN** the configuration is refused naming the workspace and setting

#### Scenario: Whitespace-only override

- **WHEN** a workspace override holds only white space
- **THEN** it is refused as invalid and is not treated as empty

#### Scenario: Invalid override in a non-selected workspace

- **WHEN** `idxr config --workspace good` runs while another workspace has an
  invalid override
- **THEN** loading fails naming the other workspace and setting

#### Scenario: Invalid override in config JSON

- **WHEN** `idxr config --json` runs with an invalid workspace override
- **THEN** the status is 1, `error` is set, `config` is null, and `problems` is
  empty

#### Scenario: Valid overrides are accepted

- **WHEN** every workspace override uses values the global settings accept
- **THEN** the configuration loads and validates without error

### Requirement: Workspace override precedence

Effective settings SHALL layer values in this order: defaults, global
configuration file, selected workspace overrides, environment variables, and
flags. Workspace overrides SHALL be part of the file layer. A workspace
override SHALL apply only when a workspace is selected and no folder for one
run replaces it. A folder given for one run SHALL use global settings, even
when a workspace names that folder. Explicit environment variables and flags
SHALL win over workspace overrides.

#### Scenario: Workspace override beats global file

- **WHEN** the active workspace sets `search.tokenizer` to `unicode` and the
  global file sets `english`
- **THEN** the run uses `unicode` for that workspace

#### Scenario: Environment or flag beats workspace override

- **WHEN** a workspace sets `search.mode` to `hybrid` and `IDXR_SEARCH` or
  `--search` sets `keyword`
- **THEN** the run uses `keyword`

#### Scenario: Named workspace selects its overrides

- **WHEN** `--workspace work` selects a workspace with a different embedding
  model and OCR language
- **THEN** the run uses the work workspace's settings and leaves the active
  workspace unchanged

#### Scenario: Folder-only run uses global settings

- **WHEN** `--folder`, `IDXR_FOLDER`, a positional folder for `index` or
  `watch`, or a terminal folder argument gives a folder for one run
- **THEN** the run uses the global settings and no workspace override

#### Scenario: Folder-only run on a workspace folder

- **WHEN** a folder-only run targets a folder that a workspace also names
- **THEN** it uses global settings; the next workspace run uses the workspace
  overrides and the existing rebuild, re-embedding, or re-OCR rule applies if
  effective settings differ

#### Scenario: Config workspace with folder override

- **WHEN** `idxr config --workspace work --folder /tmp` runs, or `IDXR_FOLDER`
  is set with `--workspace work`
- **THEN** it shows the folder override with global search and OCR values, not
  the work workspace overrides

### Requirement: Configuration commands show and preserve overrides

`idxr config` SHALL show the selected workspace's effective settings.
`idxr config --json` SHALL include effective top-level settings and stored
workspace override objects, omitting empty objects. `idxr config set` SHALL
write global settings, the setup screen SHALL show and edit global settings,
and workspace screen saves SHALL keep global settings unchanged; all SHALL
preserve workspace overrides. An effective workspace override SHALL never be
copied into global settings.

#### Scenario: Config shows active workspace values

- **WHEN** `idxr config` runs for an active workspace with overrides
- **THEN** the shown search and OCR values are that workspace's effective values

#### Scenario: Config shows an OCR-only override

- **WHEN** a workspace overrides only `ocr.language` and the global file has no
  `ocr` section
- **THEN** the text `ocr` row and `config.ocr` show the workspace's language

#### Scenario: Config JSON shows stored overrides

- **WHEN** `idxr config --json` runs with workspace overrides in the file
- **THEN** `config.search` and `config.ocr` hold effective values and
  `config.workspaces` holds each workspace's stored override objects, with
  empty override objects omitted

#### Scenario: Overrides row stays environment and flags only

- **WHEN** `idxr config` runs for a workspace with a search override
- **THEN** the `overrides` row names only environment variables and flags

#### Scenario: Config set does not flatten overrides

- **WHEN** `idxr config set` runs with no search or OCR flags or environment
  variables while the active or selected workspace has overrides
- **THEN** global search and OCR settings are unchanged and the workspace
  overrides remain

#### Scenario: Config set remote warning uses global settings

- **WHEN** a workspace override enables remote embeddings while the global
  configuration uses local embeddings
- **THEN** `idxr config set` writes the global local settings and shows no
  remote warning from the workspace override

#### Scenario: Setup screen shows stored global values

- **WHEN** the setup screen opens while the active workspace has search or OCR
  overrides
- **THEN** it shows the stored global search and OCR values, and saving without
  changes does not copy the workspace overrides into global settings

#### Scenario: Setup screen preserves overrides

- **WHEN** the setup screen saves an unrelated setting while the active
  workspace has overrides
- **THEN** the global setting changes and the stored workspace overrides remain
