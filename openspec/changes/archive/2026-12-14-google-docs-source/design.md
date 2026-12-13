# Design

## Context

See `proposal.md` for the motivation and `specs/google-docs-source/spec.md`
for the required behavior.

The project already has two external-source patterns to reuse:

- `internal/web`: a managed folder inside the workspace, a hidden SQLite state
  beside it, a lock, atomic writes, only recorded files touched, and the
  indexer reading the Markdown. The web source does not open an index or a
  model.
- `internal/mail`: an external service brought into a folder of Markdown with
  a keyring secret and a resumable sync.

The indexer reads Markdown and skips hidden entries. The configuration and the
keyring already hold a secret per source (`mail`). The `Google Docs` folder is
a second managed-source exception, beside `Web`.

## Goals / Non-Goals

**Goals**

- A local Markdown copy of the owned, non-trashed Google Docs, with a header
  that names the document.
- An incremental sync, a dry run, a status, and a deletion rule limited to
  recorded files.
- OAuth with a user-supplied client and the refresh token in the keyring.
- No change to the indexer or the chunk schema.

**Non-Goals**

- Sheets, Slides, Drive PDFs and Word files, shared documents, shared drives,
  comments, suggestions, and images.
- Rewriting links to local files or converting Drive folders to local folders.
- A bundled OAuth client, a large-sync confirmation, or a date bound.
- The heavy `google.golang.org/api` client.
- A logout or token-revocation command.

## Decisions

### D1. A managed source, not a direct file kind

`google sync` writes Markdown into `<workspace>/Google Docs`; the indexer reads
it as a note. A hidden state `.idxr-google.db` and a lock sit beside it. The
alternative, teaching the indexer `.gdoc`, would put OAuth, export, and a
remote service inside every index run and would add a time field to the chunk
schema for no benefit.

### D2. The user supplies the OAuth client

Setup asks for a Google Cloud "Desktop app" client ID and client secret. The
consent runs through a loopback redirect on `127.0.0.1` with PKCE and an
anti-forgery `state`, the scope is `drive.readonly`, and the request asks for
offline access and consent again on a re-run so a refresh token is issued. The
client secret and refresh token go to the keyring; the client ID and account go
to the config through the normal atomic, mode-0600 save. `about.get` supplies
the account email; an empty email fails the setup and stores nothing.

The browser is opened with `xdg-open` on Linux, `open` on macOS, and
`rundll32` on Windows. If the opener fails, the authorization URL is printed
and the listener stays open; the same printed URL serves a terminal whose
browser is on another machine.

The alternative, a bundled client, would put one project's quota and one
verification status behind every install, and the secret would be public
anyway. A device flow was rejected because it is meant for limited-input
devices and adds a second Google client type.

### D3. A minimal Drive REST client

The client uses `golang.org/x/oauth2` and `net/http` against
`https://www.googleapis.com/drive/v3`: `files.list` with a `q` of
`mimeType='application/vnd.google-apps.document' and trashed=false and 'me' in
owners`, `fields` limited to what the state needs, `pageSize=1000`, and
`pageToken`; `files.export` with `mimeType=text/markdown`; `files.get` for a
parent's name; and `about.get` for the account. `google.golang.org/api` would
add a large dependency and generated types for five calls.

Shared drives are excluded by not asking for them; the default corpus is the
user's My Drive. A document may list several parents: the path uses the first
parent ID in sorted order and walks the ancestors to My Drive, which is the
root document's path. The chosen parent ID is recorded so the path is stable
between runs.

### D4. The file form

One file per document, flat, named from a sanitized title and eight hex digits
of the SHA-256 of the document ID; a title with no ASCII letter or digit uses
`doc`. The body is the exported Markdown. The header is `# title`,
`Drive: <webViewLink>`, `Folder: <My Drive / ...>`, then the body. The header
values are cleaned to one line and escaped on write, so a document cannot forge
the header or a link. The file is written through a hidden temporary file at
mode 0600 and renamed into place.

The document ID hash, rather than the full ID, keeps the name short and stable;
the state holds the full ID.

### D5. Incremental sync

The state keeps each document's ID, name, modified time, Drive folder path,
file, body hash, link, status, and error. A document is exported when it is new
or its modified time, name, or folder path differs, or the local file's body
hash differs, so a hand-edited file is exported again. The body hash is the
final check. The state is updated after the file is written, so a failed write
leaves the old row and file.

A removal happens only after a complete listing and only for a row the state
recorded: a document absent from the list is trashed, deleted, or no longer
owned. A renamed or moved document writes its new file and removes the old one.
A failed or partial listing removes nothing.

### D6. Failure isolation

A rate limit is retried with a bounded backoff and the `Retry-After` header. A
403 is retried only when it names a rate limit or carries `Retry-After`; any
other 403 is that document's failure, not a retry. One document's export, size,
or write failure is recorded and the run continues. A document over Google's
export ceiling is reported by name and keeps its old copy. A token that cannot
be refreshed stops the run with a message naming `google setup`.

### D7. The folder exception and the lost state

`Google Docs` is a managed-source exception: the indexer reads it and skips the
hidden state, and nothing else in the indexed folder is written. The entry must
be a real folder: a symbolic link or a file of that name is refused. Every
document file operation goes through `os.Root`; the state, its damaged copy, and
the lock are opened by path inside the verified folder, as `internal/web` does,
because SQLite needs a path. A generated file whose state row is missing is
adopted only when its name and header agree with the document; otherwise it is
left and reported. A state row that names anything but a generated name is
dropped without touching a file. A lost state therefore does not delete
anything on that run.

### D8. The commands

`google setup` needs a terminal, takes none of the selection flags, and is the
only google subcommand that writes the configuration. `google sync` and
`google status` run headless, take `--workspace` and `--json`, and sync also
takes `--dry-run`. They refuse `--folder` and a positional argument and ignore
`IDXR_FOLDER`, like `web`. They open neither the index nor a model and do not
apply the egress refusal. The summary and status go to standard output;
progress and problems to standard error. `status` prints the account, the last
sync, the document count, and the last error, and creates nothing before the
first sync. The exit statuses follow `headless-commands`.

### D9. Security and privacy

The refresh token and client secret live in the keyring and are never logged or
written to the configuration. A test proves neither value appears in a
token-endpoint error, a refresh failure, or a damaged-state message. The
exported body and the state are untrusted: the header is escaped, document paths
go through `os.Root`, the state schema is checked, and the exported Markdown is
indexed as text. The token's scope is broad (`drive.readonly`), so setup warns
that the grant can read all of Drive and that the tool only lists and exports
owned Docs.

### D10. The unverified app

The setup warns that the user's client must be an External app published to
production, that an unverified app shows Google's warning and is subject to the
restricted-scope policy, and that a Testing app's refresh token expires after
seven days. The target is a personal Google account; a Workspace administrator
may block the app. The README repeats this; the tool cannot change the Google
Cloud project.

## Risks / Trade-offs

- **The app stays unverified** → setup and the README warn; the grant is the
  user's own app, not a shared one.
- **`text/markdown` export fidelity** → tables and images may not survive the
  export; the README states the limitation, and a document the API cannot
  export is reported, not rewritten.
- **The export ceiling** → a large document is skipped and reported; its old
  copy, if any, is kept.
- **Rate limits and quotas** → bounded backoff, one document isolated, the
  listing never half-removes.
- **A revoked or expired grant** → the sync stops and names `google setup`;
  nothing is removed.
- **The browser cannot be opened, or the terminal is remote** → the URL is
  printed and the listener stays open.
- **A document with several parents** → the first parent ID in sorted order is
  recorded, so the path is stable.
- **A lost or damaged state** → files are left, adoption is conservative, and
  the next complete sync rebuilds the state.
- **The broad scope** → setup warns; the code uses only list, export, and
  parent names.
- **Google API changes** → the client is five REST calls, so a change is a
  small patch rather than an SDK upgrade.

## Migration Plan

None. The feature is additive: the `google` section is optional, the folder is
created on the first sync, and an installation without it behaves as before.
A rollback is deleting the `Google Docs` folder and the `google` section, and
removing the keyring entries.

## Open Questions

- A fully headless server without an OS keyring: a client-secret and
  refresh-token environment override, like `IDXR_MAIL_PASSWORD`, is deferred.
- A `google remove`/logout command, and whether it revokes the grant, is
  deferred.

## Implementation Decisions

Decided while applying the change, where the artifacts above left a choice
open. Each is covered by a test.

### Setup and the grant

- **Keyring accounts carry the address.** The entries are
  `google-client-secret:<address>` and `google-refresh-token:<address>`
  under service `idxr`, as `mail:<address>` is. An account changed with
  `config set` then has no grant and `google sync` asks for setup, instead
  of copying another account's documents under the new name. A setup for
  another account deletes the entries of the one before.
- **The client ID is typed, the secret is typed unseen.** Setup prompts for
  the client ID (Enter keeps the one in the file) and reads the secret with
  echo off. Neither secret is a flag or a variable; the deferred
  environment override stays deferred. A machine without a keyring is
  refused before anything is asked.
- **The address is always printed**, opener or not, and no opener is tried
  on Linux or a BSD without `DISPLAY` or `WAYLAND_DISPLAY`. For a browser
  on another machine the redirect to `127.0.0.1` cannot arrive, so the
  address that browser ends on can be pasted into the terminal; it is held
  to the same path, host, and `state` checks as a request.
- **A redirect that does not match is refused and the listener stays open.**
  A wrong `state`, path, method, or host gets a 4xx, its code is never
  exchanged, and its `error` is not believed. No number of them ends the
  flow, which waits 15 minutes: failing on one, or on a count of them,
  would let any local process or web page abort a setup.
- **The account is confirmed before the grant is stored.** The address that
  is opened is visible to other users of the machine (it is an argument of
  the opener), and one of them could consent with an account of their own
  and have its documents copied here. Setup names the account and stores
  nothing without a `y`.
- **The exchange must return a refresh token, and the Drive scope when named.** An
  answer without a refresh token fails and stores nothing. When the token answer
  names a scope (it may omit one the request already asked for), that scope must
  include `drive.readonly`; a consent with the Drive permission switched off fails.
- **Nothing is stored unless everything succeeded.** The configuration is
  validated before the keyring is written, and a failed keyring or file
  write puts the keyring back as it was.
- **Secrets are scrubbed, not trusted to be absent.** A token-endpoint
  error is rebuilt from its `error` and `error_description`, never from the
  body, and the client secret, refresh token, and access token are removed
  from every error text, also in their URL-encoded forms, before the text
  is cut to length, so a cut cannot leave part of one.

### The Drive client

- **`https` only, no redirects.** Every endpoint must be `https` (plain
  `http` to a loopback address exists for the tests), and the client
  follows no redirect, so a token is sent nowhere else. The transport is
  Go's default one, so the proxy of the environment is used.
- **The listing is checked again here.** Besides the `q`, each file's MIME
  type, `trashed`, and `ownedByMe` are checked, and an ID that is not a
  Drive ID is skipped. `incompleteSearch`, a page token that repeats, or
  more than 100,000 documents make the listing incomplete: additions and
  updates go on, nothing is removed. A page that fails stops the run with
  status 1 and changes nothing.
- **What is retried.** 429, a 403 with `rateLimitExceeded` or
  `userRateLimitExceeded` or `Retry-After`, and 5xx: at most five attempts,
  one second doubling with jitter, `Retry-After` obeyed, each wait capped
  at 60 seconds. A 401 gets one new access token and one more attempt; a
  second 401 is a refused grant. Five documents in a row that fail because
  Drive does not answer stop the run.
- **The root is asked for once.** `files.get` on `root` gives the ID of My
  Drive, so a path ending there is `My Drive / …` and one ending in a
  folder shared by someone else starts with that folder's name. A parent
  Drive will not show ends the path; a document with no readable parent is
  in `My Drive`. Each folder is read once a run.

### The files and the state

- **The hash is of the whole file and is always compared.** The state keeps
  the SHA-256 of the file as written, header included, and every run reads
  the file and compares; there is no size-and-time shortcut, so an edit
  that keeps both is still found. The state holds no size or time columns.
- **The link is part of the comparison**, with the modified time, the
  title, and the folder path, because it is in the header.
- **The link is validated.** Only a plain `docs.google.com` address of that
  very document is written; anything else is replaced by the address built
  from the ID. The ID in the link is what later says a file is the
  document's.
- **Header escaping covers bare addresses.** Besides the characters
  Markdown acts on, a colon, an at sign, and the dot after `www` are
  escaped, so a title cannot become a link in a renderer that links bare
  addresses.
- **The body is the export, with three changes.** Invalid UTF-8 and control
  characters other than tab and line feed are removed, line ends become
  line feeds, and link reference definitions whose target is a `data:` URI
  are dropped: the Markdown export embeds every image that way, as base64,
  and an image is neither text nor downloaded. The reference in the text
  stays.
- **A title with nothing to write** is `# Untitled` in the header and
  `doc-<hash>` as the file name.
- **A row is believed only when it is self-consistent, and a file only
  while it names its document.** A row's file must be the name its own
  title and ID generate; any other row is dropped and no file is touched.
  Before a recorded file is replaced or removed, its header must still have
  the form and its `Drive` line must name the row's document; otherwise the
  file is left and named (and for a removal the row is dropped). A state
  that was edited can therefore not remove or overwrite a file of the
  person's own that happens to have a generated name. The cost: a
  hand-edited file is replaced only while its header is intact; one whose
  header was removed fails its document until the file is moved away.
- **The state and the grant are bound to the account.** The state records
  the account it was copied from, and every sync reads the account of the
  grant (`about.get`). A mismatch of either stops the run before anything
  is changed: otherwise a sync for another account would see every file as
  deleted.
- **An answer without a `files` list is a failed listing**, not an empty
  one, so a `200 {}` removes nothing.
- **The tables must be created exactly as this build creates them.** The
  recorded `CREATE TABLE` text is compared; a table with the right columns
  and no key would fail every run and never be replaced.
- **Windows.** The state's URI gets a leading slash before a drive letter,
  and the lock is taken with `LockFileEx`. Neither was run on Windows; both
  cross-compile and pass `go vet` for it. `internal/web` has the same URI
  form and no Windows lock, and was left as it is: it is outside this
  change.
- **Adoption happens at the name.** When a listed document's file name
  exists and the state does not record it, the file is taken back if its
  header has the form, its title is the document's, and its link names the
  document's ID. The document is still exported, since the lost state held
  its modified time; a file that already matches is not written again.
  Anything else at that name fails the document and is left.
- **A failed new document has no row.** Its failure is in `last_error` and
  the report. A failed existing document keeps its row and file, with the
  status and the error in the row.
- **Order of a run.** The grant is tried before the folder or the state is
  made; removals follow the complete listing; exports follow. A renamed
  document's new file is written, its old file removed, and then the row
  changed, so a run killed in between leaves a file the next run adopts.
- **A newer state is recognised before the schema is compared**, so a
  state with tables this build does not know is refused, not moved aside.

### The commands

- **A failed document is not a failed command.** `sync` exits 0 and its
  document says `ok: true` with `failed` counted, as `web sync` does.
- **`status` needs the `google` section, not the grant.** It never reads
  the keyring and never connects.
- **A dry run still talks to Google**: a token, the listing, and folder
  names. It exports nothing and writes nothing here.
- **A usage error with `--json`** writes the shared keys; when the flags
  were read, the document is the action's own.
- **No egress-log line is written**, as for `web`: no note or question is
  sent.
