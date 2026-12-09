# Design

## Context

- The transcript lives in memory for one run: an `exchange` holds the
  question, the answer text, the body kind, the cited hits, the model, and the
  prompt cost. `ask` takes a `History` of earlier exchanges and a `Previous`
  question for retrieval, and the terminal builds both from the transcript.
- The state directory already holds copied citations and exported answers,
  created mode 0700, with files 0600. `internal/export` holds the one Markdown
  form of an answer and `WriteOutside`, which refuses a destination inside the
  folder.
- The index uses `modernc.org/sqlite`, and it is a cache: it may be deleted and
  rebuilt. `internal/session` is the open application, not a stored
  conversation; the new package therefore has another name.
- A workspace is a name and a resolved folder; the folder is the stable key.
  A folder given for one run has no workspace.
- The chat has `ctrl+g`, `ctrl+s`, `ctrl+r`, `ctrl+o`, `tab`, `esc`, and the
  transcript focus keys. `ctrl+l`, `b`, and `B` are free.

## Goals / Non-Goals

**Goals:**

- Keep finished conversations across restarts, per workspace.
- Resume one in the terminal or with `ask --session`.
- Bookmark an answer or a cited source and find it again.
- Export a conversation in the same form as an answer.

**Non-Goals:**

- Syncing sessions between machines, sharing, or a hosted store.
- Editing a stored answer, searching inside sessions, or summarizing them.
- Storing the passage text or a second copy of the notes.
- A single list across workspaces by default.

## Decisions

### A separate database, in a package of its own

Sessions live in `<state dir>/sessions.db`, not in the index: the index is a
cache, while a conversation is user data. The file is created mode 0600 in a
directory created mode 0700; an existing state directory is used as it is. It
uses a write-ahead log (WAL), a busy timeout, `foreign_keys = ON`,
`secure_delete = ON`, and `PRAGMA user_version = 1`. A file with a version
this build does not know, or one that is not a database, is reported and not
written.

The package is `internal/conversation`, not `internal/sessions`:
`internal/session` already means the open configuration, index, and clients,
and `internal/sessions` would be confused with it.

### The schema

```sql
sessions(id TEXT PRIMARY KEY, folder TEXT, workspace TEXT,
         created_ns INTEGER, updated_ns INTEGER)
exchanges(session TEXT, seq INTEGER, question TEXT, answer TEXT,
          body TEXT, note TEXT, model TEXT, origin TEXT, partial INTEGER,
          at_ns INTEGER,
          prompt_tokens INTEGER, context_tokens INTEGER, answer_tokens INTEGER,
          sources_used INTEGER, sources_dropped INTEGER,
          PRIMARY KEY(session, seq))
citations(session TEXT, seq INTEGER, number INTEGER, path TEXT, kind TEXT,
          first_line INTEGER, last_line INTEGER, page INTEGER, heading TEXT,
          PRIMARY KEY(session, seq, number))
bookmarks(session TEXT, seq INTEGER, citation INTEGER, at_ns INTEGER,
          PRIMARY KEY(session, seq, citation))
```

`citation` is 0 for a bookmarked answer and the citation number otherwise.
Foreign keys cascade from a session to its exchanges, citations, and
bookmarks. An index on `sessions(folder, updated_ns)` serves the list.

Only the cited sources are stored, and only their path, kind, locator, and
heading, never the passage text: the note is already in the index, and copying
it would make the session file a second copy of the corpus. The answer text and
the prompt cost are stored because the model's words and the cost line exist
nowhere else.

### Identity and the workspace key

The id is `YYYYMMDDTHHMMSS-<six hex>` in UTC: sortable, readable, and unique
without a counter. The title is the first question, trimmed, and the local
time. `--session` takes the full id.

A session belongs to the resolved folder, not the name: a rename keeps the
session, and two workspaces cannot share a folder. The stored name is a label.
`list --all` shows sessions of a folder no workspace names any more, which is
what a removed workspace leaves; without it they would be unreachable.

A folder given for one run is not a workspace. The chat does not save there and
says so once; `sessions` and `ask --session` refuse `--folder` as a usage
error, because there is no workspace to scope the conversation to.

### What is saved, and when

The terminal saves each finished exchange once, in a command, after the answer
settles: question, answer text (prose), body kind, a note for a refused filter
or no room, the model and its origin, the prompt cost, the partial flag, and
the cited sources. The save is off the screen's update step; a failure is a
note and does not stop the chat. A failure that means the session is gone
(another process deleted it, which the store reports as a missing parent row)
clears the id, so the next answer starts a new session; a store that is merely
busy is retried by the timeout and reported the same way.

The terminal stores every finished exchange: answered, passages, nothing
found, a refused filter, no room, and a model that failed or returned nothing.
A stopped or cut-off answer is stored as partial. `ask --session` stores every
outcome of the answer service too, but an invalid filter is a usage error
before the store is opened, so a refused filter is stored only by the
terminal. A run that fails before the search stores nothing.

Deleting the open session keeps the transcript, so the new session that starts
with the next answer holds only that answer while the screen shows the older
ones. That is accepted: the screen is the record of what was asked, and the
new session is the record of what is asked after the deletion.

The terminal says once per run, on the first save, that the conversation is
kept under the state directory and how to delete it. The README says the same.

### The bounds

After a save, the store deletes its oldest sessions beyond 100 per workspace
and its oldest exchanges beyond 200 in the session. The foreign-key cascade
removes their citations and bookmarks. The caps are constants, not settings.

### The history screen

`ctrl+l` opens one screen with Sessions and Bookmarks, switched with `tab`. In
Sessions: `enter` resumes, `n` starts a new conversation, `d` deletes after a
confirmation where `y` accepts and any other key cancels (the workspace
screen's confirmation), `x` exports to a new `session-<stamp>.md` under the
state directory's `exports` and shows its path, and `esc` returns. In
Bookmarks: `enter` opens and `d` removes. The screen windows its rows the way
the workspace screen does.

Resuming loads the session's exchanges in order, up to the exchange bound,
into the transcript and sets its id. The model, its origin, the prompt cost,
the partial flag, and the body kind are restored. The citation rows are
rebuilt from the stored sources with no passage text: the rail, the reference
line, and opening the note at its locator work; the copy and export of such a
citation are the reference line, as the spec says. A resumed exchange whose
cited note is gone shows a notice.

In a folder-only chat the screen lists nothing and says the conversation is
not saved.

Starting a new conversation empties the transcript and clears the id; the next
finished exchange creates the session. Deleting the open session clears the id
and keeps the transcript, so the next answer starts a new session.

### Bookmarks

In the transcript focus, `b` bookmarks the selected citation and `B` the
answer; pressing the same key again removes it. The row is a pointer: session,
exchange, and citation number. The list shows the question with the answer's
first line or the source's path and locator. Opening an answer bookmark
resumes the session at that exchange; opening a citation bookmark opens the
source view. A bookmark never copies the answer or the source text.

### The command

```
idxr sessions list [--all] [--json]
idxr sessions show <id> [--json]
idxr sessions export <id> --out <file> [--force] [--json]
idxr sessions delete <id> [--json]
```

The workspace is chosen like every other command; `--folder` is refused.
`list` is scoped to the selected workspace, and `--all` adds sessions of a
folder no workspace names; `show` and `delete` find an id in any workspace.
`list` prints the id, title, time, and exchange count. `show` prints each
exchange with its sources; a partial answer is marked, and a body that is not
prose is printed as its sentence. `delete` removes the rows and nothing else
and needs no prompt, because the id is explicit. A machine with no store lists
nothing and exits 0.

`--json` is one document with the shared `version` and `command`: `sessions`
for a list, the session and exchanges for a show, the file and session id for
an export, and the id for a delete. A failure carries `error`. The statuses
are 0, 1 (unknown id, an unreadable store, a file that cannot be written), and
2 (usage).

### The export

One Markdown file: a title with the workspace and time, then each complete
prose exchange through `export.Markdown`, and a line naming the exchanges left
out because they are partial or not prose. A source is its reference line; the
citation form omits the quote when the passage is empty, so a stored source is
the reference alone.

The readback in `internal/export/harden.go` requires each source-list item to
hold a reference and a quote. It gains the second valid shape: an item that is
the reference line only, with the same checks on the reference text. Without
it, `sound` rejects every session source and the writer falls back to "The
answer could not be written here safely", including when `w` exports a resumed
answer.

Each exchange is written and checked as a saved answer on its own, and the
left-out line is appended after the last one; the whole file is not checked
again, because the line would fail the "sources last" rule. The file is written
by `export.WriteOutside` with the workspace folder, through the same checks
`ask --out` uses, so a destination inside the folder is refused and an existing
file needs `--force`.

The alternative, `export.Write`, was rejected: it passes an empty folder and
does not keep the rule.

### `ask --session`

The command loads the session by id in the selected workspace and refuses an
id from another folder with a message naming it. It builds the conversation the
way the terminal does: of the last eight answered exchanges, prose contributes
its question and answer and a "nothing found" body contributes the fixed
sentence "The notes do not cover that."; the other bodies are left out. The
last stored question is `Previous`, so a follow-up such as "and why?" retrieves
against the right subject. The finished exchange is appended with the same
builder as the terminal.

If the answer succeeds but the save fails, the answer is printed, the document
carries the cause in `error`, and the status is 1, as `ask --out` treats a file
that cannot be written. The `ask` document gains `session`, empty without the
flag; the document version does not move, because an added key is not a
breaking change.

### Privacy

The store holds questions and answers, which can be sensitive. It is created
private, never holds a key or a password, and `secure_delete` keeps a deleted
answer out of the free pages. The first save is disclosed in the chat, and
`sessions delete` removes one conversation. There is no switch to turn saving
off; the feature is saving, and the README says where the file is and how to
remove a conversation.

## Risks / Trade-offs

- **A file of answers is sensitive.** → 0600, no secrets, `secure_delete`, a
  disclosure line, one command to delete, and the README names the file.
- **Every exchange is a write.** → one short transaction in WAL, off the
  screen's update step.
- **The store grows.** → 100 sessions and 200 exchanges, oldest dropped.
- **A resumed citation has no passage text.** → it is the reference line, and
  opening it reads the note; the copy and export say the same.
- **A stored answer is not the note.** → the note stays in the index; a session
  is a record of what was asked and answered.
- **A removed workspace orphans its sessions.** → `list --all` shows them, and
  they can be deleted by id.

## Migration Plan

None. A new database is created on the first save; an existing state directory
gains one file. Deleting it loses the conversations, not the notes or the
index.
