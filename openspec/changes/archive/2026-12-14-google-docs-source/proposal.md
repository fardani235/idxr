# Proposal

## Why

A person writes in Google Docs as well as in local notes, but idxr has no copy
of those documents. A question cannot cite a document beside a note, and the
text lives only in Google's service: it is not in the folder, not in the
index, and not in an answer's sources. Keeping a local, searchable copy lets a
question cite a document the same way it cites a note.

## What Changes

- Add `idxr google setup`, `idxr google sync`, and `idxr google status`.
- Setup takes a user-supplied OAuth client, runs the consent flow, and stores
  the refresh token and the client secret in the keyring. The client ID and the
  account are recorded in the configuration.
- Sync lists owned, non-trashed Google Docs through Drive with the
  `drive.readonly` scope, exports each as Markdown, and writes it into a
  managed `Google Docs` folder inside the indexed folder.
- Each file starts with a small header: the title, the Drive link, and the
  Drive folder path. The body is the exported document.
- A hidden state database in the managed folder records each document's ID,
  name, modified time, local file, content hash, link, folder path, status,
  and error, plus the last sync and the last error. The next run is
  incremental, and a deletion is limited to a path the state recorded.
- `sync --dry-run` reports the additions, updates, and removals and writes
  nothing.
- A document is skipped and reported when it is over the export size ceiling;
  a rate limit is backed off, and one failed document does not stop the run.
- The managed folder is a second managed-source exception to "idxr writes
  nothing inside the indexed folder"; the indexer reads the Markdown and skips
  the hidden state.

## Capabilities

### New Capabilities

- `google-docs-source`: the OAuth setup and the stored grant, the Drive
  listing and export, the managed folder and state, the file form, incremental
  sync and deletion, the dry run, and the commands that manage them.

### Modified Capabilities

- `configuration`: a `google` section for the client ID and account, the
  keyring entries for the client secret and refresh token, and the client ID
  and account environment variables.
- `headless-commands`: `google` joins the non-interactive entry points; its
  flags, its JSON form, and its exit status; the managed-source folder
  exception and the egress sentence.
- `corpus-indexing`: the managed-source exception now covers the `Google Docs`
  folder and its hidden state beside `Web`.

## Impact

- A new `internal/gdocs` package: the OAuth flow, the token store, the minimal
  Drive REST client, the Markdown export, the managed folder and state, and
  the sync.
- `cmd/idxr/google.go`: the three subcommands, their help and JSON, and
  `dispatch` gains `google`.
- `internal/config`: the `google` section, validation, the `config` output,
  and the `config set` flags for the client ID and account.
- `internal/session`: the folder checks and the managed-source exception.
- The indexer needs no change: it reads the exported Markdown and skips hidden
  entries.
- A new dependency, `golang.org/x/oauth2`, and a small Drive REST client over
  `net/http`; the heavy Google API client is not used.
- The README section on sources, the command list, the storage table, and
  `idxr google --help`.
- Tests for the OAuth token store, the Drive listing and export, the state,
  the incremental sync, deletions, the dry run, and the commands.
