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
- `messages(uid, path, hash, fetched_at)`: the UIDs that were written, with the
  file to remove when the message is gone. The UID set is the fetch source.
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
   directories for the mailbox. The `since` bound is kept: it is the user's
   choice, not the mailbox's.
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
bound skipped. The summary names the active bound.

The bound uses the server's `UID SEARCH SINCE`, which compares the day the
server received the message (`INTERNALDATE`), not the `Date` header used in the
file path. This is the one date the server can filter on without fetching every
message. A message above the highest written UID is always fetched, so a clock
difference between the sender and the server cannot hide new mail.

This is why `--all` exists: without it, a date bound would be a permanent cut.

### Writes are atomic, and a lock prevents two syncs

A message is rendered into a temporary directory beside its final path, then
renamed into place. The state row is written after the rename, in the same
transaction that commits the batch. A crash leaves either the old state and a
temporary directory (cleaned on the next run) or the new files and the new
state, never a half-written `message.md` that the indexer could read.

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
