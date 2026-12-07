# Proposal

## Why

idxr can index a folder of Markdown and PDF files, but not a mailbox. A
personal Gmail account is reachable over IMAP with an app password, and Gmail
returns each message as MIME. Bringing that mail into a folder as Markdown and
PDF lets idxr answer questions about it with its existing index, chunking,
citations, and token budget, without a new index format.

## What Changes

- Add `idxr mail setup`, `idxr mail sync`, and `idxr mail status`.
- `setup` verifies an app password before writing anything, stores it in the
  operating system keyring, and records the account address and output folder
  in the configuration.
- `sync` finds the mailbox Gmail marks as All Mail by its `\All` special-use
  attribute, falling back to `[Gmail]/All Mail`, and reads it read-only. It
  writes one Markdown file per message, with PDF attachments beside it, into
  the configured mail folder. Only the text parts and PDF attachments are
  fetched from the server.
- The sync records the UIDs it has written. Each run fetches the current UIDs
  that are not recorded, newest first, and removes the files of messages that
  are gone. A changed `UIDVALIDITY` discards the state and the generated files
  for that mailbox and starts again.
- `--since DATE` bounds the messages fetched and is remembered; a later `--all`
  clears the bound and fetches the older mail that was skipped.
- Quoted replies are trimmed conservatively before the body is written.
- The app password is never written to the configuration file.
- The mail folder must not overlap the indexed notes folder or idxr's own
  cache and configuration directories.
- `idxr mail status` reports the last successful sync, the last error, counts,
  and problems. `sync` supports `--json`, `--quiet`, `--dry-run`, `--since`,
  `--all`, and `--yes`.

Out of scope: sending mail, Gmail labels, thread merging, non-PDF attachments,
doctor integration, and a single index over notes and mail. The mail folder is
indexed by pointing idxr at it.

## Capabilities

### New Capabilities

- `mail-sync`: authenticate to an IMAP mailbox, find All Mail, incrementally
  fetch messages without changing the mailbox, render each as a Markdown file
  with its PDF attachments, keep the generated folder equal to the mailbox, and
  report what happened.

### Modified Capabilities

- `configuration`: new `mail` settings (account address and output folder), the
  default folder, the overlap rules, and the rule that the app password is not
  in the file.
- `headless-commands`: the `idxr mail` command surface, its flags, its JSON
  documents, and its exit status.

## Impact

- New `cmd/idxr/mail.go` and `internal/mail` (IMAP client, MIME decoding,
  rendering, state).
- `internal/config` gains a `mail` section, its flags, and its environment
  variables.
- `go.mod` gains `github.com/emersion/go-imap/v2` and
  `github.com/emersion/go-message`; `golang.org/x/net` becomes a direct
  dependency for the HTML conversion, and `golang.org/x/text` becomes direct
  only if the code imports it. The password prompt uses
  `github.com/charmbracelet/x/term`, which is already a direct dependency.
- No change to the index schema, the walker, the chunker, or the chat.
- The generated mail folder is written by the mail command, never by idxr.
