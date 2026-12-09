# sessions Specification

## Purpose

Defines the stored conversations: where they live, what they hold, their
bounds, the command that manages them, continuing one with `ask`, the
terminal history screen, bookmarks, and the export of a conversation.

## Requirements

### Requirement: The session store

The tool SHALL keep sessions in a database file under its state directory, mode
0600 in a directory created mode 0700, and SHALL record for each session the
workspace name, the folder, and its exchanges: the question, the answer, the
body kind, the cited sources with path and locator, the model and its origin,
the prompt cost, and the time. It SHALL NOT store a key, a password, or
another secret. A store of a newer version, or one that is not a database,
SHALL be reported and not written.

#### Scenario: A conversation survives

- **WHEN** the tool is closed and started again
- **THEN** the saved session is listed with its exchanges and citations

#### Scenario: The file is private

- **WHEN** the store is created
- **THEN** its directory is created mode 0700 and its file mode 0600

#### Scenario: No secrets

- **WHEN** a session is saved
- **THEN** the store holds no API key and no mail password

#### Scenario: A store from a newer build

- **WHEN** the store records a version this build does not know
- **THEN** it is reported and not written

#### Scenario: A file that is not a store

- **WHEN** the file at the store path is not a database
- **THEN** it is reported and not written

### Requirement: The store is bounded

The store SHALL keep at most 100 sessions per workspace and 200 exchanges per
session, dropping the oldest session or exchange when a new one would exceed
either bound. A workspace is its folder, so a rename keeps its sessions.
Deleting a session SHALL remove its exchanges and its bookmarks, and SHALL NOT
remove an exported file or a note.

#### Scenario: The session bound

- **WHEN** a workspace reaches 100 sessions and another is saved
- **THEN** the oldest session is gone and the new one is listed

#### Scenario: The exchange bound

- **WHEN** a session reaches 200 exchanges and another is added
- **THEN** its oldest exchange is gone

#### Scenario: Delete one session

- **WHEN** a session is deleted
- **THEN** its exchanges and bookmarks are gone, and no file or note is
  removed

### Requirement: The sessions command

`idxr sessions` SHALL accept `list`, `show <id>`, `export <id> --out <file>`,
and `delete <id>`. `list` SHALL show the selected workspace unless `--all` is
given; `show` and `delete` SHALL find an id in any workspace. `--folder` SHALL
be a usage error. The status SHALL be 0 on success, including a list with no
store, 1 when the session is not found, the store cannot be read, or the file
cannot be written, and 2 on a usage error.

#### Scenario: List

- **WHEN** `idxr sessions list` runs
- **THEN** it prints the workspace's sessions with their id, first question,
  time, and exchange count, and writes nothing

#### Scenario: Orphaned sessions

- **WHEN** `list --all` runs after a workspace was removed
- **THEN** its sessions are listed with their stored workspace name

#### Scenario: An orphaned id

- **WHEN** `show` or `delete` names a session of a removed workspace
- **THEN** it is found by id

#### Scenario: Unknown id

- **WHEN** the id does not exist
- **THEN** the status is 1 and the message names the id

#### Scenario: A folder for one run

- **WHEN** `sessions` is given `--folder`
- **THEN** the status is 2 and nothing runs

#### Scenario: No store

- **WHEN** the machine has no store
- **THEN** a list prints nothing and the status is 0

### Requirement: The sessions document

With `--json`, each action SHALL write one document with the shared `version`,
`command`, and `action`, and these keys: `list` has `sessions`; `show` has `session` and
`exchanges`, each with its `citations`; `export` has `file` and `session`;
`delete` has `session`. A failure SHALL carry `error`.

#### Scenario: A list document

- **WHEN** `sessions list --json` runs
- **THEN** the document holds `sessions` and no error

#### Scenario: A show document

- **WHEN** `sessions show <id> --json` runs
- **THEN** the document holds `session` and its `exchanges` with `citations`

### Requirement: A conversation is exported

An exported conversation SHALL be one Markdown file: a title with the
workspace and time, then each complete prose exchange through the answer form,
and a line naming the exchanges left out because they are partial or not
prose. A source SHALL be its reference line, with no quote. Each exchange SHALL
be checked as a saved answer on its own, and the left-out line SHALL be
appended after the last one.

#### Scenario: A conversation file

- **WHEN** `sessions export <id> --out <file>` runs
- **THEN** the file holds the title, the prose exchanges, and their sources

#### Scenario: An exchange that is not exported

- **WHEN** the conversation holds a partial or non-prose exchange
- **THEN** it is not written as an answer and the last line names it

### Requirement: A conversation export is written safely

The file SHALL be written by the export writer, refused inside any workspace's
folder, and refused when it exists unless `--force` is given.

#### Scenario: A file inside a folder

- **WHEN** the destination is inside an indexed folder
- **THEN** the status is 1 and nothing is written

#### Scenario: An existing file

- **WHEN** the file exists and `--force` is not given
- **THEN** the status is 1 and the file is unchanged

### Requirement: ask continues a session

`ask --session <id>` SHALL continue the session in the selected workspace, give
the answer service the last answered exchanges the terminal would use and the
last stored question as the previous one, append the finished exchange, and
name the session in its document. A session of another workspace, an unknown
id, or `--folder` with `--session` SHALL be an error. Without `--session`,
`ask` SHALL write nothing.

#### Scenario: Continue

- **WHEN** `ask --session <id> "and the next step?"` runs
- **THEN** the answer uses the stored exchanges and the new exchange is
  appended to that session

#### Scenario: A follow-up without a subject

- **WHEN** the new question names no subject
- **THEN** the last stored question is used as the previous one for retrieval

#### Scenario: One-shot writes nothing

- **WHEN** `ask` runs without `--session`
- **THEN** the store is unchanged

#### Scenario: Another workspace

- **WHEN** the id belongs to another workspace
- **THEN** the status is 1 and the message names the workspace

### Requirement: A failed save does not lose the answer

When an answer is written but its exchange cannot be saved, `ask` SHALL print
the answer, carry the cause in the document's `error`, and exit 1.

#### Scenario: The store is full or gone

- **WHEN** the answer succeeds and the store refuses the exchange
- **THEN** the answer is printed, `error` names the cause, and the status is 1

### Requirement: The terminal keeps a conversation

The terminal chat SHALL save every finished exchange to the current session,
including a refused filter, a run with no room, and a model that failed or
returned nothing; a stopped or cut-off answer SHALL be stored as partial. It
SHALL say once per run that the conversation is kept and how to delete it. A
folder given for one run is not a workspace, so that chat SHALL NOT save and
SHALL say so. Deleting the open session SHALL clear its id and keep the
transcript.

#### Scenario: Every exchange is saved

- **WHEN** an answer finishes in the chat
- **THEN** its question, answer, citations, model, origin, and prompt cost are
  in the current session

#### Scenario: The first save is disclosed

- **WHEN** the run saves its first exchange
- **THEN** one line says the conversation is kept under the state directory
  and how to delete it

#### Scenario: A folder for one run

- **WHEN** the chat runs with a folder given for one run
- **THEN** it says the conversation is not saved and writes no session

#### Scenario: Delete the open session

- **WHEN** the open session is deleted
- **THEN** its id is cleared, the transcript stays, and the next answer starts
  a new session

### Requirement: The history screen

`ctrl+l` SHALL open a history screen with Sessions and Bookmarks. In Sessions,
`enter` SHALL resume, `n` SHALL start a new conversation, `d` SHALL delete
after a confirmation that `y` accepts, and `x` SHALL export to a new file under
the state exports and show its path. In Bookmarks, `enter` SHALL open and `d`
SHALL remove. A folder-only chat SHALL show an empty list and say it is not
saved.

#### Scenario: Resume

- **WHEN** a session is chosen
- **THEN** its exchanges fill the transcript, with their model, origin, and
  prompt cost, and the next answer is added to it

#### Scenario: A new conversation

- **WHEN** a new conversation is chosen
- **THEN** the transcript is empty and the next answer starts a session

#### Scenario: Delete asks first

- **WHEN** a session is chosen for deletion
- **THEN** the screen asks for confirmation and only `y` removes it

#### Scenario: Export from the screen

- **WHEN** export is chosen for a session
- **THEN** a new file is written under the state exports and its path is shown

#### Scenario: A folder-only chat

- **WHEN** the history screen is opened in a folder-only chat
- **THEN** it says the conversation is not saved and lists nothing

### Requirement: Bookmarks

A bookmark SHALL name an answer or one cited source of an exchange, SHALL
record the session, the exchange, and the citation when it is one, and SHALL
appear in the history screen with the question and the answer or the source.
`b` SHALL bookmark the selected citation and `B` the answer; a second press
SHALL remove it. A bookmark SHALL NOT copy the answer or the source text.

#### Scenario: Bookmark a citation

- **WHEN** `b` is pressed on one selected citation
- **THEN** that source is in the bookmark list with the question

#### Scenario: Bookmark an answer

- **WHEN** `B` is pressed on an answer
- **THEN** the answer is in the bookmark list with its question

#### Scenario: Press again to remove

- **WHEN** the same bookmark is made twice
- **THEN** the second press removes it

#### Scenario: Open and remove

- **WHEN** a bookmark is opened or removed in the history screen
- **THEN** the answer resumes at its exchange or the source opens, and a
  removal leaves the stored exchange unchanged
