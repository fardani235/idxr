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
be a real folder: a symbolic link or a file of that name is refused, and every
operation goes through `os.Root`. A generated file whose state row is missing is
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
exported body and the state are untrusted: the header is escaped, paths go
through `os.Root`, the state schema is checked, and the exported Markdown is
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
