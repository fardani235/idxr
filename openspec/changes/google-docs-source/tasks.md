# Tasks

## 1. Configuration and keyring

- [ ] 1.1 Add the `google` section (`client_id`, `account`) to the configuration: defaults, normalization, the `config` output, the `--google-client-id` and `--google-account` flags of `config set`, and the `IDXR_GOOGLE_CLIENT_ID` and `IDXR_GOOGLE_ACCOUNT` variables. Reject a client ID without the `.apps.googleusercontent.com` suffix, an account with a display name, and a section with only one of the pair; accept an absent section or both values empty. Verify with config tests for the shown, written, and rejected values, the partial pair, and that validation does not read the keyring.
- [ ] 1.2 Add the keyring entries for the client secret and the refresh token under the `idxr` service, with constants and a clear error when either is missing. Verify a round trip with the memory keyring, that neither value appears in the configuration file, and that a token-endpoint error, a refresh failure, and a damaged-state message carry neither value.

## 2. OAuth setup

- [ ] 2.1 Add the consent: build the authorization URL for `drive.readonly` with offline access, PKCE, an anti-forgery `state`, and consent on a re-run; check the returned `state`; listen on `127.0.0.1`; open the browser with `xdg-open`, `open`, or `rundll32`; print the URL and keep listening when the opener fails; exchange the code; store the client secret and refresh token; call `about.get` for the account and fail on an empty email; and write the client ID and account through the atomic, mode-0600 save. Verify with a fake token endpoint and opener: the scope, the PKCE verifier, the state check, the per-system opener, the printed fallback, the stored tokens, the account, the empty-email refusal, and the configuration mode.
- [ ] 2.2 Add the warnings and refusals: the External app, production, unverified warning, restricted-scope policy, Testing-app expiry, full-Drive read, and the personal-account target with the Workspace caveat; the refusal without a terminal; the refusal of `--workspace` and `--json`; and the rule that a refused consent stores nothing. Verify the warning text, the exit status 2 cases, and that a refusal leaves the keyring and the configuration unchanged.

## 3. The Drive client

- [ ] 3.1 Add a minimal Drive REST client over `net/http` and `golang.org/x/oauth2`: list owned non-trashed Docs with `fields` and `pageToken`, export a document as `text/markdown`, read a parent's name, build the folder path from the first parent ID in sorted order with `My Drive` at the root, and read the account through `about.get`. Verify with a fake Google server: the query, the fields, pagination, the export body, the parent path with one and several parents, the root path, and the account email.
- [ ] 3.2 Add the failure rules: refresh once on 401; retry a 403 only with a rate-limit reason or `Retry-After`, and treat any other 403 as that document's failure; back off a 429 with jitter within a bound; report a document over the export ceiling and keep its old copy; and isolate one failed document. Verify each against the fake server, including a token that cannot be refreshed.

## 4. The managed folder and state

- [ ] 4.1 Add `Google Docs` and `.idxr-google.db`: the `meta` and `docs` tables, the state version, the last sync, the last error, a lock, a rollback journal, a busy timeout, mode 0600 in a folder created 0700, a damaged state moved aside and reported, and a newer state refused. Refuse a symbolic link or a file at the folder name, and make a second writer fail with the lock message. Verify the modes, the real-folder refusals, the version, both repairs, the lock, and that the indexer skips the hidden state, journal, lock, and temporary files.
- [ ] 4.2 Add the generated name, the temporary file, and adoption: a slug plus eight hex digits of the document ID hash, `doc` for a title with no ASCII letter or digit, a name-only removal rule, and adoption of a matching file after a lost state. Verify a user file is left and reported, a lost state removes nothing, an edited state row is dropped without touching its file, and an adopted file is reused.

## 5. The file form

- [ ] 5.1 Write the header (`# title`, `Drive: <link>`, `Folder: <path>`), clean and escape each header value to one line, and write the body atomically at mode 0600. Name the file from the title and the ID hash, replace the old name when the title changes, and use the deterministic parent path. Verify the header, a title and folder path with control characters, the mode, the atomic replacement, the rename, and a document with several parents.

## 6. Sync and the dry run

- [ ] 6.1 Add the incremental sync: list, compare modified time, name, folder path, and local body hash, export the changed, keep the unchanged, remove a recorded file only after a complete listing when the document is absent, update the state after the write, and report the counts. Verify with the fake Drive: new, changed, unchanged, hand-edited, renamed, moved, deleted, unowned, a failed listing removes nothing, a partial listing removes nothing, and a failed document keeps its file.
- [ ] 6.2 Add `sync --dry-run`: report the additions, updates, and removals; create no folder, state, lock, or file. Verify on a workspace with and without the folder.

## 7. The commands

- [ ] 7.1 Add `idxr google setup|sync|status`, dispatch `google`, add `./google` to the folder rule, accept `--workspace` and `--json` on sync and status, accept `--dry-run` on sync, and give setup none of them. Refuse `--folder` and a positional argument, ignore `IDXR_FOLDER`, open no index and no model, and do not apply the egress refusal. Print the summary and status on standard output and progress and problems on standard error, and print the account, last sync, document count, and last error in `status`, with zero counts before the first sync. Verify each subcommand, the JSON keys, setup with a selection flag, a missing setup, an unknown workspace, an unconfirmed remote model that does not stop it, no index created, and the exit statuses.
- [ ] 7.2 Verify that indexing a workspace reads the exported files and skips the hidden state, its journal, its lock, and its temporary files, by counting the indexed files and checking the state names are absent.
- [ ] 7.3 Correct the `internal/session.CheckFolder` comment and any managed-source check for the two managed folders. Verify a folder holding `Web` and `Google Docs` is accepted and the comment no longer claims that nothing is written inside the indexed folder.

## 8. Documentation

- [ ] 8.1 Add the Google Docs source section to the README: the setup and the unverified app, the personal-account and Workspace caveat, the managed folder and hidden state, the export form, the incremental sync and removals, the dry run, the limits, and the commands. Correct the "one place idxr writes inside the folder" statements at `README.md:69,242,440,636,2260`, `cmd/idxr/main.go`, `cmd/idxr/web.go`, and the assertion in `cmd/idxr/web_test.go:866`; add the command list entry and the storage table row, and `google --help`. Verify the documented commands run as written and the updated test passes.

## 9. Integration checks

- [ ] 9.1 Run `gofmt -l cmd internal`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/gdocs ./cmd/idxr`. Verify all pass.
- [ ] 9.2 Run `openspec validate google-docs-source --strict`, `openspec validate --all --strict`, and `openspec validate --archived --strict`. Verify all pass.

## Workflow follow-up

- Review the change before implementation.
- Apply the change, then archive it after review and verification.
