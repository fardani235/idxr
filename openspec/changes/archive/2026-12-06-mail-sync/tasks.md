# Tasks

## 1. Configuration and credential

- [x] 1.1 Add `mail.address` and `mail.folder` to the configuration: the default (Linux `$XDG_DATA_HOME` or `~/.local/share`, macOS `~/Library/Application Support`, Windows `%APPDATA%`, under `idxr/mail/<address>`), the rule that the default is accepted even inside the configuration directory, a bare address, `~` expansion, an absolute folder, and refusal when a named folder overlaps the indexed folder or the cache or configuration directories in either direction. Add `--mail-address`/`--mail-folder`, `IDXR_MAIL_ADDRESS`/`IDXR_MAIL_FOLDER`, `idxr config` output, and `idxr config set`, with tests for each.
- [x] 1.2 Add the keyring entry `mail:<lower-case address>` and `idxr mail setup`: read the password with echo off through `github.com/charmbracelet/x/term`, or from `IDXR_MAIL_PASSWORD` when there is no terminal; connect to verify it; then store the password when a keyring is available and write the address and folder. Store nothing when no keyring is available, refuse when neither the keyring nor the variable is present, and report a wrong password without writing anything.

## 2. The mail source

- [x] 2.1 Verify the dependencies before writing the adapter: fetch `github.com/emersion/go-imap/v2` and `github.com/emersion/go-message`, confirm the `imapclient` package and, if used, the `imapserver` package, compile a trivial client under Go 1.26, and record the versions in `go.mod`.
- [x] 2.2 Add `internal/mail` with a `Source` interface and an IMAP adapter using `go-imap/v2/imapclient`: TLS, app-password login, `LIST` with `SPECIAL-USE` to find `\All` (fallback `[Gmail]/All Mail`), `EXAMINE`, `UIDVALIDITY`, `UID SEARCH ALL`, `UID SEARCH SINCE`, `BODYSTRUCTURE`, and part fetches. Never issue `STORE`, `COPY`, `MOVE`, or `EXPUNGE`.
- [x] 2.3 Decode MIME with `go-message`: headers, `text/plain` preference, `text/html` fallback, charsets, nested multipart, and attachment metadata. Convert HTML with the `x/net/html` tokenizer (drop scripts and styles, keep blocks and links).
- [x] 2.4 Add the hidden state database (`.idxr-mail.db`): `meta(version)`, `mailboxes(uid_validity, since, last_sync, last_error)`, `messages(uid, path, hash, fetched_at)`, and `failed(uid, reason, at)`. Rebuild a damaged database with a warning. Add the `flock` sync lock, reusing the pattern in `internal/index/lock_flock.go`.

## 3. The sync core

- [x] 3.1 Implement the first sync: read the current UIDs, fetch the missing ones newest first in batches, render each message, rename it into place, insert its row, and commit the batch. Deleting the mail folder and running sync rebuilds it.
- [x] 3.2 Implement the incremental sync: fetch the UIDs that are not recorded, remove the files of recorded UIDs that are gone, resume after an interruption, retry failed messages, and reset the state and files and clear the date bound when `UIDVALIDITY` changes, fetching the whole mailbox. A network failure stops the run, and the next run resumes. A structure parse error for a batch is isolated to the message that caused it, which is recorded failed while the rest of the batch is written.
- [x] 3.3 Implement the date bound and backfill: `--since YYYY-MM-DD` uses `UID SEARCH SINCE`, always keeps new UIDs above the highest written, records the bound, keeps it on later runs, lets `--all` clear it and fetch the older missing mail, and states the bound in the summary.
- [x] 3.4 Implement the large-sync consent: count the filtered missing set without fetching a body, ask above 20,000, require `--yes` without a terminal, exit 2 when it is missing, and exit 0 when the question is declined.
- [x] 3.5 Implement `--dry-run`: report what would be fetched and removed, write nothing, create no folder, and fetch no body.

## 4. Rendering

- [x] 4.1 Write `message.md`: `# <subject>`, the From/To/Date/Message-ID header block, `## Message`, and the body. Use the `Date` header or `INTERNALDATE`, keep the message's offset in the path, fall back to a hash of `UIDVALIDITY` and the UID when `Message-ID` is absent, and cap the body at 2 MiB.
- [x] 4.2 Trim quoted replies with the conservative rule and test the cases it must keep.
- [x] 4.3 Write PDF parts beside the message with safe names, count other attachments without downloading them, fetch a part up to its size cap, report a skipped oversized part, and remove a message's directory on deletion.
- [x] 4.4 Clean temporary directories left by an interrupted run.

## 5. The command surface

- [x] 5.1 Add `mail` to `dispatch` and `runCommand` in `cmd/idxr/headless.go`, and add `cmd/idxr/mail.go` with `setup`, `sync`, and `status`, an own flag set (`--json`, `--quiet`, and the sync flags; no `--folder`), and help text.
- [x] 5.2 Write the sync summary to standard output and progress to standard error; add the JSON documents with `version`, `command`, `action`, `ok`, and the specified keys; set the exit statuses (0 success, nothing new, or a declined question; 1 failure or not configured; 2 usage or a large sync without a terminal and without `--yes`; 128 plus the signal number, 130 for SIGINT).
- [x] 5.3 Implement `idxr mail status`: address, folder, last successful sync, last error, message count, in text and JSON; exit 1 when not configured or the state is unreadable, and 0 before the first sync.
- [x] 5.4 Update the README and the command help with the app-password steps, the default folder, the folder overlap rule, the generated-folder warning, and the follow-up `idxr --folder` command.

## 6. Tests and verification

- [x] 6.1 Rendering and HTML tests with MIME fixtures: plain, HTML only, nested multipart, quoted-printable, base64, non-UTF-8 charset, PDF part, other part, quoted reply, empty subject, missing `Message-ID`, oversized part, tables, links, entities, scripts, malformed HTML, and a missing </head>.
- [x] 6.2 Sync and state tests with a fake `Source`: first sync, incremental, deletion, `UIDVALIDITY` reset (including with a date bound, fetching mail outside it), interruption and resume, failed retry, a batch structure parse error isolated to its message, an edited and a deleted generated file, a version 1 state upgrade, `--since` with the server date, `--all` backfill, `--dry-run`, the lock, and a damaged database.
- [x] 6.3 Adapter tests with a scripted IMAP fake or the `imapserver` package: `LIST` special use, the name fallback, `EXAMINE`, `UID SEARCH SINCE`, `BODYSTRUCTURE`, part fetch, a wide structure refused before it is parsed, and authentication failure redaction.
- [x] 6.4 Command tests: JSON documents, exit statuses, interruption, the no-terminal large-sync rule, the declined question, `mail status` before and after a sync, and the folder overlap refusal.
- [x] 6.5 Run `gofmt -l .`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/mail ./cmd/idxr`.
- [x] 6.6 Add the opt-in live test behind `IDXR_LIVE_IMAP` and run it once against the real account; document that it is not part of the default suite. (Run on 2026-12-06 against the configured Gmail account: 16 messages fetched, 0 skipped attachments, 0 failed, bound 2026-12-03, 16.9 s. The test, `make live-mail`, and the README note are in place.)
- [x] 6.7 Run `openspec validate mail-sync --strict` and `openspec validate --all --strict`.
