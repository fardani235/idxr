# Tasks

## 1. The store

- [ ] 1.1 Add `internal/conversation`: create `<state dir>/sessions.db` with a write-ahead log (WAL), a busy timeout, foreign keys on, `secure_delete` on, `user_version` 1, mode 0600 in a directory created mode 0700. Report a store whose version this build does not know, or one that is not a database, and leave it unchanged. Test the created modes, the pragmas, a second open, the newer version, and the not-a-database file.
- [ ] 1.2 Add the records: a session with its id, folder, and name; an exchange with the question, answer, body, note, model, origin, partial flag, prompt cost, time, and its cited sources; list (scoped and `--all`), show, and delete; and the bounds of 100 sessions per workspace and 200 exchanges per session with the oldest dropped. Test a round trip, the cascade to citations and bookmarks, the bounds, the absence of a key or password, and that a deleted answer is not left in free pages.
- [ ] 1.3 Add the builder from an exchange: question, prose answer or body kind, the note, the model and its origin, the partial flag, the prompt cost, and the cited sources with their path, kind, locator, and heading. Test prose, passages, refused, no-room, a model failure, and a partial answer.

## 2. The command

- [ ] 2.1 Add `idxr sessions list|show|export|delete`, dispatch `sessions` and add it to the names a folder must be written as `./sessions`, support `--workspace`/`IDXR_WORKSPACE` and `--all`, refuse `--folder`, and write text or `--json` with the documented keys. Test the list order and id, an orphaned session with `--all`, an orphaned id with `show`, a successful delete, a shown exchange, an unknown id, a usage error, the list/show/delete JSON keys, and that `list` with no store exits 0.
- [ ] 2.2 Export a conversation: a title with the workspace and time, each complete prose exchange through `export.Markdown`, a line naming partial or non-prose exchanges left out, reference-only sources, and `export.WriteOutside` with the folder, `--force`, and the existing-file rule. Make the citation form leave the quote out when the passage is empty, and teach the readback in `internal/export/harden.go` the reference-only source item. Test the file, the left-out line, the refusal inside the folder, `--force`, that a partial exchange is left out, and that a source with no passage still writes the answer.

## 3. Ask

- [ ] 3.1 Add `ask --session <id>`: load the session in the selected workspace, refuse another workspace, an unknown id, or `--folder` with `--session`, pass the last eight answered exchanges as history with the terminal's mapping and the last stored question as previous, append the finished exchange, and add `session` to the document (empty without the flag). A save failure after a good answer prints the answer, carries the cause in `error`, and exits 1. Test the continued answer, a follow-up with no subject, the store unchanged without the flag, each refusal, the document field, and the save failure.

## 4. The terminal

- [ ] 4.1 Save each finished exchange in a command after the answer settles, using the shared finished rule; create the session lazily and name it after the first question; disclose the first save once; do not save in a folder-only run and say so; on a save failure that means the session is gone, clear the id. Test a saved exchange, the disclosure, the folder-only run, and a failed save.
- [ ] 4.2 Add the history screen on `ctrl+l` with Sessions and Bookmarks, the workspace's sessions, windowing, and the keys: `enter`, `n`, `d` with a `y` confirmation, `x` to a new file under the state exports with its path, and `esc`; a folder-only chat shows an empty list with the not-saved line. Deleting the open session clears its id and keeps the transcript. Test the screen, both sections, a delete, the open-session delete, an export, the folder-only chat, and a narrow terminal.
- [ ] 4.3 Resume a session: load its exchanges in order, restore the model, origin, prompt cost, partial flag, and body, rebuild the citations without passage text (copying or exporting one is its reference line), fill the transcript, set the id, and use the recent turns and previous question as the live chat does; start a new conversation on `n`; show a notice when a cited note is gone. Test a resume, a copied and an exported stored citation, a follow-up answer, a new conversation, and the missing note.
- [ ] 4.4 Bookmark with `b` and `B`: the selected citation or the answer, stored as a pointer, with a second press removing it; list the bookmarks, open an answer at its exchange and a citation in the source view, and remove one. Test both keys, the toggle, the list, opening, and removal.

## 5. Documentation

- [ ] 5.1 Add the README section on sessions: the file and its location, what is stored and what is not, the bounds, the disclosure, the history screen and its keys, bookmarks, `idxr sessions`, `ask --session`, and orphaned sessions with `--all`. Update the storage table, the keys table, the recall sentence, and the "nothing is written anywhere else" sentence; add `--session` to `ask --help` and a `sessions --help`.

## 6. Verification

- [ ] 6.1 Run `gofmt -l cmd internal`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/conversation ./internal/tui ./cmd/idxr`.
- [ ] 6.2 Run `openspec validate persistent-conversations --strict` and `openspec validate --all --strict`.
