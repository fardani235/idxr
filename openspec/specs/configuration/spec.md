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

The config command and the non-interactive commands SHALL build their settings
from the defaults, then the file, then environment variables, then flags. A
workspace named by `IDXR_WORKSPACE` or `--workspace` SHALL select its folder; a
folder named by `IDXR_FOLDER` or `--folder` SHALL be used for the run and not
written by it, except `contents`, which uses the workspace's folder, refuses
`--folder`, and ignores `IDXR_FOLDER`. Showing or validating the settings SHALL
NOT write the file.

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

#### Scenario: The contents command uses the workspace

- **WHEN** `idxr contents` runs with `IDXR_FOLDER` set and no `--workspace`
- **THEN** the selected workspace's index is printed and the folder variable is
  ignored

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
- **THEN** its folder and the global settings are shown, the file's active
  workspace is still marked, and the file is unchanged

#### Scenario: A folder for one run is shown

- **WHEN** `--folder` names a folder
- **THEN** `config.folder` is that folder and the file is unchanged

#### Scenario: Another workspace's folder is missing

- **WHEN** a workspace other than the selected one names a missing folder
- **THEN** that folder is a problem and the status is 1

#### Scenario: There is no workspace

- **WHEN** the file holds no workspace
- **THEN** the problem names the setup screen and the status is 1

### Requirement: The config set command

`idxr config set` SHALL write the configuration from its flags and the
environment over the current file. It SHALL write atomically with mode 0600,
keep unknown keys, record the current version, and refuse an invalid result, a
folder that cannot be used, a folder that holds the cache or configuration
directory, or a folder another workspace names, leaving the file unchanged.
`--folder` SHALL set the folder of the workspace named by `--workspace`, or of
the active workspace when none is named.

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
- **THEN** that workspace's folder changes, its name stays, and the active
  workspace is unchanged

#### Scenario: Another workspace is written

- **WHEN** `config set --workspace work --folder` runs
- **THEN** the work workspace's folder changes and the active workspace stays
  as it was

#### Scenario: The environment is written

- **WHEN** `IDXR_WORKSPACE` and `IDXR_FOLDER` are set for `config set`
- **THEN** that workspace's folder is written and the active workspace stays as
  it was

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
