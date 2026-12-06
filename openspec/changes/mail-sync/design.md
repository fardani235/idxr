# Design

## Context

See `proposal.md` for the motivation.

The binary already has subcommands in `cmd/idxr/headless.go`: `dispatch`
recognises the first argument, `runCommand` runs it, and `newReportFlags`
provides `--folder` and `--json`. The configuration is version 1, keeps unknown
keys, and layers defaults, file, environment, then flags. The keyring wrapper
(`internal/llm/secret.go`) takes a service and an account. The SQLite driver is
`modernc.org/sqlite`. The index reads only Markdown and PDF files from one
folder through `os.Root`.

Gmail exposes All Mail under a localized name. The stable selector is the
`\All` special-use attribute (RFC 6154); `[Gmail]/All Mail` is only the English
name. An app password requires 2-Step Verification, and a Workspace
administrator can block app passwords.

## Goals / Non-Goals

**Goals:**

- One command that keeps a local mail folder equal to All Mail.
- No change to the index, the walker, the chunker, or the chat.
- No change to the mailbox, and no download of attachments that are not PDFs.
- Honest resumption and an honest backfill after a date bound.

**Non-Goals:**

- Sending mail.
- Labels and thread merging.
- Non-PDF attachments.
- Doctor integration.
- One index over notes and mail.

## Decisions

### The command is `idxr mail`, in this binary

`cmd/idxr/mail.go` dispatches `setup`, `sync`, and `status`; the work lives in
`internal/mail`. `cmd/idxr/headless.go` gains `mail` in `dispatch` and a
`runMail` case in `runCommand`; without both, `idxr mail sync` would be read as
a question to the interactive interface.

The mail command uses its own flag set, not `newReportFlags`, because the
shared helper adds `--folder`, which belongs to the indexed folder. Mail has
`--json`, `--quiet`, and the sync flags; the output folder is always
`mail.folder`.

Alternative: a second binary `cmd/idxr-mail`. Rejected: it duplicates flag
parsing, help, configuration loading, and the release process.

### Markdown and PDF are the boundary

The sync writes files in the forms the indexer already reads. It does not
insert rows into the index, and it does not know where the index is. No schema
version, no new source kind, no change to citations or the source view.

### State is a hidden SQLite database in the mail folder

`<mail.folder>/.idxr-mail.db` holds:

- `meta(version)`: the state schema version, 1.
- `mailboxes(uid_validity, since, last_sync, last_error)`: one row per account.
  `since` is the active `--since` bound, empty when none. `last_sync` is the
  last successful run and `last_error` the last failure, so status can show
  both.
- `messages(uid, path, hash, size, mtime_ns, fetched_at)`: the UIDs that were
  written, with the file to remove when the message is gone. The size and
  modification time of `message.md` let a later run tell that the file was
  edited or removed. The UID set is the fetch source.
- `failed(uid, reason, at)`: messages that could not be parsed. They are not
  written, so they remain in the missing set and are tried again.

The indexer's walker skips hidden entries, so the database and its WAL files are
invisible to it. The database lives in the folder so that deleting the folder
is a complete reset, and so that moving the folder keeps the state with the
files.

A damaged state database is renamed to `.idxr-mail.db.damaged` and rebuilt with
a full sync and a warning; the folder is generated and safe to replace.

Alternatives: a JSON state file (slow to rewrite at 100,000 messages), or state
in the configuration (wrong place for per-message rows).

### All Mail is found by its special-use attribute

After login, the sync sends `LIST` with `RETURN (SPECIAL-USE)` and picks the
mailbox whose attributes contain `\All`. When no mailbox has it, it uses
`[Gmail]/All Mail` if it exists. When neither exists, the run fails with a
message that names All Mail.

The mailbox is opened with `EXAMINE`, not `SELECT`: the read-only variant
matches the promise that a sync changes nothing.

### IMAP, read-only, with parts

The client is `github.com/emersion/go-imap/v2/imapclient`; MIME decoding is
`github.com/emersion/go-message`, which handles charsets, nested multipart, and
RFC 2231 filenames.

For each message the sync fetches `BODYSTRUCTURE` first, then fetches only:

- the `text/plain` part, or the `text/html` part when there is no text part;
- each `application/pdf` attachment.

Non-PDF attachments are counted and never downloaded. A text part is fetched up
to 16 MiB and the written body is capped at 2 MiB. A PDF part is fetched up to
64 MiB; a larger one is counted, skipped, and reported. A message whose
structure cannot be read is reported and skipped; there is no whole-message
fallback, because it would download the attachments the sync promises not to
fetch.

Fetching uses `BODY.PEEK[...]`, so no message is marked read. The sync never
issues `STORE`, `COPY`, `MOVE`, or `EXPUNGE`.

New dependencies: `go-imap/v2` (the `/imapclient` package), `go-message`;
`golang.org/x/net` (HTML) becomes direct. `golang.org/x/text` becomes direct
only if the code imports it; `go-message` handles the charsets. The password
prompt uses `github.com/charmbracelet/x/term`, which is already direct.

### The incremental algorithm

1. `EXAMINE` All Mail. Read `UIDVALIDITY`.
2. If the stored `UIDVALIDITY` differs, remove the message rows and generated
   directories for the mailbox, and clear the date bound. A reset rebuilds the
   whole mailbox; keeping the bound would delete older mail and then not fetch
   it again, while the warning says the mailbox is fetched again.
3. Read the current UID set with `UID SEARCH ALL`, and remember the highest
   written UID.
4. Missing UIDs = current UIDs minus the UIDs in `messages`.
5. If `since` is set, ask the server for `UID SEARCH SINCE YYYY-MM-DD` and keep
   only the missing UIDs in that answer, plus every missing UID above the
   highest written UID, so new mail is never lost to a clock difference.
6. Fetch the missing UIDs newest first in batches. For each message, render it,
   rename it into place, insert its `messages` row, and commit the batch. A
   failure goes to `failed` and is reported; it stays missing, so the next run
   tries it again.
7. Deleted UIDs = recorded UIDs minus the current set. Remove their directories
   and rows.
8. Update `last_sync` or `last_error`.

An interrupted run loses nothing: the next run recomputes the missing set from
the committed rows and does not fetch written messages again.

The set is stored in SQLite, not only a high-water mark, because deletion and
backfill both need the full set.

### The date bound and the backfill

`--since DATE` sets the bound for the run and records it in `mailboxes.since`.
DATE is `YYYY-MM-DD`. A later run without the flag keeps the recorded bound.
`--all` clears it and fetches every missing UID, including older mail that the
bound skipped. A `UIDVALIDITY` reset also clears it, because the reset
rebuilds the whole mailbox. The summary names the active bound.

The bound uses the server's `UID SEARCH SINCE`, which compares the day the
server received the message (`INTERNALDATE`), not the `Date` header used in the
file path. This is the one date the server can filter on without fetching every
message. A message above the highest written UID is always fetched, so a clock
difference between the sender and the server cannot hide new mail.

This is why `--all` exists: without it, a date bound would be a permanent cut.

### Writes are atomic, and a lock prevents two syncs

A message is rendered into a temporary directory beside its final path, then
renamed into place. The state row is written after the rename, in the same
transaction that commits the batch, and records the size and modification
time of the new `message.md`. A crash leaves either the old state and a
temporary directory (cleaned on the next run) or the new files and the new
state, never a half-written `message.md` that the indexer could read.

Every run stats each recorded `message.md`. A file that is missing, or whose
size or modification time differs from the record, is fetched and written
again. An edit or a deletion in the generated folder is repaired, which is
what the README and the command help promise.

`<mail.folder>/.idxr-mail.lock` is held for the duration of a sync, using the
`flock` pattern in `internal/index/lock_flock.go` and its non-Unix fallback; a
second sync exits 1 with a message. `mail status` opens the database read-only
and does not take the lock.

### One message, one directory

```
<mail.folder>/<year>/<month>/<YYYY-MM-DD>-<uid>-<hash8>/
    message.md
    attachment-<n>-<name>.pdf
```

The date is the message's `Date` header when it parses, and its `INTERNALDATE`
otherwise. The path uses the date with its own offset, so a message cannot move
between months when the reader's time zone changes. `hash8` is the start of the
hash of the `Message-ID`; when the header is absent, it is the hash of
`UIDVALIDITY` and the UID. The subject is not in the path: it is user text and
can hold separators.

`message.md` starts with `# <subject>` and a header block, then `## Message`
and the body. The heading path the chunker records is `<subject> / Message`.

### Rendering details

- A plain-text body is used as it is after the quoted reply is trimmed.
- An HTML-only body is converted with the `x/net/html` tokenizer: scripts and
  styles are dropped, block elements become line breaks, list items keep a
  marker, entities are decoded, links become their text with the target in
  parentheses, and whitespace is normalized.
- The body is capped at 2 MiB; a longer body is cut at a rune boundary with a
  note.
- The quoted reply is cut at the first trailing block that starts with an
  attribution line matching `On … wrote:`, `-----Original Message-----`, or
  `From: …` followed by `Sent:` or `Date:`, together with the quoted lines
  below it. A quote above new text stays. When the rule is unsure, it keeps the
  text.

### Credentials

The password goes to the keyring under service `idxr`, account
`mail:<lower-case address>`. There is no `--password` flag: a command-line
argument is visible in the process list and in shell history. Setup reads the
password from the terminal with echo off through
`github.com/charmbracelet/x/term`'s `ReadPassword`. With no terminal, it reads
`IDXR_MAIL_PASSWORD`. When a keyring is available it stores the password there;
when none is, it stores nothing and uses the environment on each run. With
neither, setup refuses.

Setup connects first, then stores the password and writes the address and
folder only after the connection succeeded. A wrong password is reported
without quoting it, and the message names the app password page and the
2-Step Verification requirement, because those are the two usual causes.

### The mail folder default and the overlap rules

On Linux, `mail.folder` defaults to `$XDG_DATA_HOME/idxr/mail/<address>` or
`~/.local/share/idxr/mail/<address>`. On macOS it defaults to
`~/Library/Application Support/idxr/mail/<address>`. On Windows it defaults to
`%APPDATA%\idxr\mail\<address>`. The default is a data location, not the cache,
because a full rebuild is measured in hours for a large mailbox and a cache may
be cleared.

A `~` is expanded and the folder is stored absolute. Configuration validation
refuses a mail folder that the user names when it is the indexed folder, inside
it, or contains it; when it is inside the cache directory; when it is inside
the configuration directory; or when it contains the cache or configuration
directory. The default mail folder is the one exception: on macOS and Windows
it sits inside the configuration directory, and it is accepted. This keeps the
generated mail out of the notes corpus and out of the tool's other directories.
A mail folder that does not exist is accepted; the first sync creates it.

### A large sync asks first

Before fetching, the sync counts the messages it would fetch: the missing set
after the bound, without fetching a body. Above 20,000, a terminal run asks;
`--yes` skips the question; without a terminal, `--yes` is required and its
absence exits 2. A declined question fetches nothing, writes nothing, says so,
and exits 0.

### JSON and exit statuses

The documents follow the existing envelope: `version` (the document version,
1), `command` (`mail`), `action` (`sync`, `status`, or `setup`), `ok`, and
`error`. The sync document carries `address`, `folder`, `fetched`, `skipped`,
`removed`, `failed`, `bound`, `dry_run`, and `problems`. The status document
carries `address`, `folder`, `last_sync`, `last_error`, `messages`, and
`problems`. The setup document carries `address`, `folder`, `problems`, and
`error`.

Exit statuses: 0 on success, nothing new, or a declined question; 1 on
authentication, network, disk, state, or configuration failure; 2 on a usage
error or a large sync without a terminal and without `--yes`; 130 on interrupt.
`mail status` exits 1 when no address is configured or the state cannot be
read, and 0 after a successful read, including before the first sync.

### `--dry-run` reads, never writes

It connects, discovers All Mail, reads the UID set, and reports how many
messages would be fetched and removed. It creates no folder, writes no state,
fetches no body, and does not ask the large-sync question.

## Implementation Decisions

Choices the specification left open, made during implementation:

- **Dependency versions.** `github.com/emersion/go-imap/v2 v2.0.0-beta.9`
  (the newest; the module has no stable v2 release) and
  `github.com/emersion/go-message v0.18.2`. Both build under Go 1.26 with
  `CGO_ENABLED=0`. `golang.org/x/text` stays indirect: only `go-message/charset`
  imports it.
- **The server is fixed.** The adapter dials `imap.gmail.com:993` and the
  host is not a setting, so an edited configuration cannot send the app
  password elsewhere. Tests inject a `Source`, or point the adapter at a local
  server through its internal options.
- **UID sets are expanded by the sync, not the library.** `SearchData.AllUIDs`
  panics on an open-ended range and allocates any range a server names; the
  adapter refuses an open range and more than 10,000,000 UIDs before it
  allocates.
- **Every read has a deadline** of two minutes, and dialing and the TLS
  handshake of 30 seconds; a cancelled run closes the connection. Each
  command also has an overall deadline (open 2 minutes, a search or a batch
  of structures 10 minutes, a part 30 minutes), so a server that answers
  slowly on purpose cannot hold a run.
- **The connection is measured before the library parses it.** The go-imap
  client parses a BODYSTRUCTURE by recursion without a depth limit and
  buffers strings without a size limit. A guard under the client follows the
  response syntax far enough to refuse a response nested more than 256
  parentheses deep, larger than 128 MiB (literals included), or holding more
  than 4,064 parenthesized lists. The list limit matters because a structure
  can be wide without being deep: a flat multipart with a million leaves
  fits under the byte limit and would be parsed into a much larger tree. The
  guard accepts a literal only in an untagged FETCH, LIST, LSUB, or STATUS
  response and refuses one anywhere else, so it can never skip bytes the
  library parses as structure. go-imap is not forked: an unsolicited FETCH
  can reach its parser whatever the client asks for, so the guard is needed
  in any case.
- **The parsed structure has its own part limit.** After the guard, the walk
  refuses a structure with more than 4,000 leaves, so the `Part` slice cannot
  grow without bound even if the connection guard is bypassed. The first
  1,000 leaves are rendered; the rest are counted as skipped attachments.
- **A parse error is isolated to its message.** The IMAP library does not
  export its decoder error type, so a response parse error is recognized by
  its text and returned as a response error, not a network failure. The sync
  opens a new connection and splits the batch until the message that caused
  the error is alone; that message is recorded as failed and tried again, and
  the rest of the batch is written. A network or protocol failure still stops
  the run.
- **A search answer must be trustworthy before files are removed.** A
  `UID SEARCH ALL` answer in sequence numbers, or one that finds nothing, or
  less than nine in ten of the messages the mailbox reports, stops the run:
  otherwise a faulty answer would remove the local copy of every message.
- **A first sync needs a folder of its own.** An existing folder without
  sync state that holds anything but the sync's hidden files and year
  directories is refused, and so are a file system root, the home directory,
  and a folder that holds it, because a reset removes the directories the
  sync generates.
- **The state database is not trusted.** It is opened with
  `trusted_schema` off, and a schema holding any object the sync did not
  create, such as a trigger or a view, is treated as damage and rebuilt.
- **Memory per message is bounded.** The PDFs of one message are held up
  to 128 MiB in all; the rest are skipped as oversized. An HTML body is
  converted from its first 4 MiB, and a body that is cut is not searched for
  a quoted reply.
- **An attachment that cannot be fetched fails the message.** It is tried
  again on the next run, so a passing server error does not lose a PDF; a
  part that is not a PDF when it arrives is skipped and reported.
- **What is skipped.** `skipped` in the summary and the document counts
  attachments that were not downloaded: those that are not PDFs and PDFs over
  the cap. A PDF is a part typed `application/pdf` or `application/x-pdf`, or
  a generic binary part named `*.pdf`; its bytes must start with `%PDF-`
  within the first KiB or it is not written. A forwarded `message/rfc822`
  part is one skipped attachment and is not opened. At most 1,000 parts of
  one message are read.
- **The `--since` exemption applies once something is written.** The rule
  "every missing UID above the highest written UID" has no highest UID on a
  first run, so there the bound alone decides; otherwise a first run with a
  bound would fetch everything.
- **Resets clear only generated directories.** A `UIDVALIDITY` change, a
  damaged state, or an address change removes only directories that match
  `YYYY/MM/YYYY-MM-DD-<uid>-<hash8>` and the hidden temporary directories, so
  a file the user put in the folder survives. A recorded path that does not
  match that pattern is never removed; it is reported.
- **The state records the address.** A folder reused for another address is
  reset, as for a changed `UIDVALIDITY`, because two accounts can share a
  `UIDVALIDITY`.
- **A declined question writes no message and no bound.** The empty state
  database and the folder may already exist, because the sync takes the lock
  and reads the state before it can count.
- **The lock does not wait.** A second sync of the same folder exits 1 at
  once instead of waiting for the first.
- **Addresses are narrower than RFC 5322.** `mail.address` accepts a local
  part of letters, digits, and `._%+-`, and a dotted domain, because the
  lower-cased address is a folder name and a keyring account name.
- **Setup flags.** `mail setup` takes `--mail-address` and `--mail-folder`,
  the names `config set` uses. With a terminal and no address, it asks for
  one. With a keyring and a terminal it asks for the password even when
  `IDXR_MAIL_PASSWORD` is set; without a keyring it uses the variable.
- **Sync from the environment.** `mail sync` runs when the address comes
  from `IDXR_MAIL_ADDRESS` and no configuration file exists, so a container
  can sync with variables only.
- **Body text is made inert.** Header and body text are cleaned of control
  and bidirectional characters, body lines that would open a heading, a
  setext underline, or a code fence are escaped, and header values are
  escaped as inline Markdown. HTML link targets are kept only for `http`,
  `https`, and `mailto`.
- **Overlap rules also hold for the default folder**, except the exemption
  for the configuration directory: the default may not be inside the notes or
  the cache.
- **First run in the terminal.** A configuration file without an indexed
  folder, as `mail setup` writes on a fresh machine, opens the setup screen as
  a first run.
- **Files are private.** The folder and message directories are created with
  mode 0700, files with 0600, and every file is synced before the rename that
  publishes its directory.

## Risks / Trade-offs

- **Backfill cost.** Lifting a date bound can fetch years of mail. The count and
  the confirmation bound the surprise, but the run can take hours.
- **Attachment size.** A PDF above the cap is skipped and reported. A message
  whose structure cannot be read is reported, counted as failed, and retried;
  there is no whole-message fetch, so a non-PDF attachment is never downloaded.
- **HTML quality.** Conversion loses layout. Tables become lines, images are
  dropped, and link targets are appended rather than rendered.
- **Quoted-reply heuristics.** Some clients quote in ways the rule does not
  recognize. The rule keeps text when unsure, so the failure is duplication.
- **Localized mailboxes.** The `\All` attribute is the stable selector; the name
  fallback covers a service that omits it.
- **App password policy.** Personal Gmail still allows app passwords with
  2-Step Verification. A Workspace account may block them, and then OAuth is
  the only route; the error message says so.
- **Dependency surface.** Two emersion modules enter the main module. Verify
  the import paths and the Go 1.26 build before implementation; the password
  prompt uses an existing dependency.
- **The mail folder is generated.** A user who edits a generated file loses the
  edit on the next sync. The README will say so.

## Testing

- Rendering: table tests with MIME fixtures (plain, HTML-only, nested
  multipart, quoted-printable, base64, non-UTF-8 charset, PDF part, other part,
  quoted reply, empty subject, missing `Message-ID`, oversized part).
- HTML conversion: tables, links, entities, scripts, styles, malformed input.
- Sync core: a fake `Source` for the first sync, incremental fetch, deletion,
  `UIDVALIDITY` reset, an interrupted batch, a failed message retried, `--since`,
  `--all` backfill, and `--dry-run`.
- State: the UID set survives a reopen; a commit between rename and row is
  recovered; a damaged database is rebuilt; the lock refuses a second sync.
- Adapter: a scripted IMAP fake or the `imapserver` package from the same
  module covers `LIST` special use, `EXAMINE`, `BODYSTRUCTURE`, part fetch, and
  authentication failure redaction.
- Command: JSON documents, exit statuses, the no-terminal rule, the declined
  question, status before and after a sync, and the folder overlap refusal.
- A live test against a real account is opt-in behind `IDXR_LIVE_IMAP`, like
  the existing opt-in Ollama test, and is not part of the default suite.
