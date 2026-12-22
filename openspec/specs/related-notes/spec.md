# related-notes Specification

## Purpose

Finds notes related to a cited passage from the workspace index, through stored meaning vectors or keyword fallback, so a reader can move from one citation to nearby material without leaving the terminal or the local interfaces.

## Requirements

### Requirement: Related notes from a stored passage

The operation SHALL accept a workspace and the same locator as a citation read: a path and at least one locator field naming one stored passage. It SHALL examine at most 60 candidates and return up to 6 other files' best related passages, one passage per file, in rank order, excluding every passage of the cited file. Equal scores SHALL be ordered by the smaller chunk id. It SHALL read only the existing index, open no model, write nothing, and send nothing.

#### Scenario: Related from an exact locator

- **WHEN** a request supplies a locator that matches one stored passage in a workspace with related material
- **THEN** it returns that passage as `source` and related passages from other files in rank order

#### Scenario: The cited file is excluded

- **WHEN** other passages of the cited passage's file would rank highly
- **THEN** none of them appears in `related`

#### Scenario: One passage per file

- **WHEN** one other file has several passages with high similarity
- **THEN** `related` holds only the best-ranked passage of that file

#### Scenario: Candidate bound

- **WHEN** the first 60 candidates belong to fewer than 6 other files
- **THEN** the lookup returns those files and examines no further candidates

#### Scenario: Equal scores have a stable order

- **WHEN** two related files have equal scores
- **THEN** the passage with the smaller chunk id appears first

#### Scenario: No related passages

- **WHEN** a valid source passage has no other passage that qualifies
- **THEN** the operation succeeds with `related` empty

#### Scenario: Read-only and no egress

- **WHEN** the operation runs for a workspace whose remote configuration was not confirmed
- **THEN** it proceeds, contacts no model or embedding backend, changes no file, and sends nothing

### Requirement: Related lookup failures

The operation SHALL fail when the workspace, folder, or index cannot be used, when no passage matches the locator, or when the locator matches more than one passage and asks for more locator fields. A missing, unfilled, older, newer, pending, or changed index SHALL fail without creating or changing it. A failure SHALL carry no secret and no passage text in its error message.

#### Scenario: Missing or ambiguous passage

- **WHEN** the locator matches no stored passage or matches more than one
- **THEN** the operation fails, and an ambiguous match names the locator fields that can narrow it

#### Scenario: Stored citation without a character range

- **WHEN** a stored PDF or EPUB citation supplies the locator of a page or chapter holding several passages
- **THEN** the lookup fails as ambiguous and asks for more locator fields instead of guessing

#### Scenario: Unusable index

- **WHEN** the index is missing, unfilled, of an older or newer schema, has a pending write-ahead log, changes during the read, or cannot be read
- **THEN** the operation fails without creating or changing any index file

#### Scenario: Unknown workspace or folder

- **WHEN** the configuration has no workspace, the workspace is unknown, or its folder cannot be used
- **THEN** the operation fails naming the workspace or folder problem

#### Scenario: Errors carry no content

- **WHEN** a related lookup fails
- **THEN** the error message carries no secret and no passage or file text

### Requirement: Meaning-based related ranking

Meaning-based ranking SHALL run when the index records an embedding model, positive dimensions, and vectors, and the cited passage has a stored vector of that size. It SHALL rank others by stored cosine similarity under the selected workspace's effective relevance floor. The configured embedding backend and model need not match. It SHALL report mode `meaning` and SHALL NOT embed the cited passage or contact any backend. A partly embedded corpus SHALL return the available ranking with a notice.

#### Scenario: Meaning ranking uses stored vectors

- **WHEN** the cited passage has a stored vector and other passages have vectors
- **THEN** results are ordered by cosine similarity, mode is `meaning`, own-file passages are excluded, and no embedding request is made

#### Scenario: Configured model differs or is absent

- **WHEN** the configured embedding backend is empty or another model but the index records stored vectors and the cited passage has one
- **THEN** meaning ranking runs with mode `meaning` and no backend is contacted

#### Scenario: Effective relevance floor applies

- **WHEN** a passage's cosine is below the effective relevance floor of the selected workspace
- **THEN** it is not returned, and a workspace `search.min_cosine` override changes which passages qualify

#### Scenario: Partly embedded corpus

- **WHEN** the index holds vectors for only some passages and the cited passage has one
- **THEN** the available vectors are ranked, `notice` names the incomplete coverage, and no backend is contacted

### Requirement: Keyword fallback for related notes

Keyword fallback SHALL run when meaning-based related ranking is unavailable: the index has no usable embeddings, the cited passage has no stored vector, or the vector state cannot be used. It SHALL rank other passages by keyword matches from the cited passage text with the tokenizer recorded in the index, report mode `keyword`, and include a notice explaining the fallback. When the text yields no searchable keyword, it SHALL return an empty list with a notice.

#### Scenario: Keyword-only workspace

- **WHEN** the index holds no embeddings and the cited passage text has searchable words
- **THEN** related passages are keyword matches from the text, mode is `keyword`, a fallback notice is set, and the cited file is excluded

#### Scenario: Cited passage without a stored vector

- **WHEN** the index holds embeddings but the cited passage has no stored vector
- **THEN** keyword fallback runs, mode is `keyword`, a notice explains the fallback, and no backend is contacted

#### Scenario: Damaged vector state

- **WHEN** the stored vector state cannot be used for meaning ranking
- **THEN** keyword fallback runs with mode `keyword` and a notice

#### Scenario: No searchable keyword

- **WHEN** the cited passage text yields no searchable keyword for the recorded tokenizer
- **THEN** the operation succeeds with `related` empty, mode `keyword`, and a notice

#### Scenario: Recorded tokenizer applies

- **WHEN** the index records a trigram or unicode tokenizer
- **THEN** the fallback query is built for that recorded tokenizer

### Requirement: Related notes document

A related success SHALL produce one document with `version` 1, `command` `related`, `ok` true, `workspace`, `mode`, `notice`, `source`, `related`, and an empty `error`. `mode` SHALL be `meaning` or `keyword`. `source` is the located passage and `related` is a rank-ordered list, `[]` when empty. HTTP failures use the API error envelope; MCP failures use tool errors; `idxr related --json` writes a failure document with `ok` false, `mode` empty, `source` null, `related` `[]`, and `error` set.

#### Scenario: Successful document

- **WHEN** the related operation succeeds
- **THEN** the document has `ok` true, `version` 1, `command` `related`, the workspace, mode, notice, source passage, related entries, and an empty `error`

#### Scenario: Empty related list

- **WHEN** no related passage qualifies
- **THEN** `related` is `[]`, not null, and `error` is empty

#### Scenario: Command failure document

- **WHEN** `idxr related --json` fails
- **THEN** the document has `ok` false, `mode` empty, `source` null, `related` `[]`, and `error` set

#### Scenario: HTTP and MCP failure shapes

- **WHEN** the HTTP endpoint or MCP tool fails
- **THEN** it returns the shared API error envelope or MCP tool error, not a success document

### Requirement: Related passage entries

`source` SHALL carry the `PassageDocument` fields: `path`, `kind`, `heading`, `locator`, `first_line`, `last_line`, `page`, `char_start`, `char_end`, and `text`. Each `related` entry SHALL carry those same fields plus `number`, starting at 1 in rank order. Related entries SHALL NOT carry `score`, `in_keyword`, or `in_vector` keys.

#### Scenario: Source fields

- **WHEN** a related document holds `source`
- **THEN** it carries path, kind, heading, locator, first_line, last_line, page, char_start, char_end, and text

#### Scenario: Related entry fields

- **WHEN** a related document holds entries in `related`
- **THEN** each entry carries number from 1 and the same passage fields, and no score or in-vector or in-keyword key

### Requirement: Terminal related screen

From a selected citation in the transcript or source view, `R` SHALL open a related screen for that citation. The screen SHALL list up to 6 related rows in rank order, each with path and section or locator, name the cited source and mode, show `notice` when set, and say when none are related. Movement and paging keys SHALL select rows, a scrollbar SHALL show when rows overflow, `enter` SHALL open a row, and `esc` SHALL return or cancel a loading lookup.

#### Scenario: Open from the transcript

- **WHEN** the transcript is focused on an answer citation and the user presses `R`
- **THEN** the related screen opens for that citation and shows its related rows in rank order

#### Scenario: Open from the source view

- **WHEN** the source view is open on a citation and the user presses `R`
- **THEN** the related screen opens for that citation

#### Scenario: Rows name path and section

- **WHEN** a related passage sits in a Markdown section or another document
- **THEN** its row shows the path and the section heading or the document's locator

#### Scenario: Mode and notice are shown

- **WHEN** keyword fallback was used
- **THEN** the screen names `keyword` mode and shows the notice

#### Scenario: Paging and scrollbar

- **WHEN** the related rows do not fit the screen
- **THEN** `pgup` and `pgdn` move a page, a scrollbar appears, and the mouse wheel scrolls the list

#### Scenario: Loading and cancellation

- **WHEN** the related lookup is still running and the user presses `esc`
- **THEN** the screen says it is reading, the lookup is cancelled, the opening screen returns, and a late result is ignored

#### Scenario: Open a related passage

- **WHEN** the user selects a related row and presses `enter`
- **THEN** the source view opens at that related passage, and `esc` returns to the related screen

#### Scenario: Return to the opening screen

- **WHEN** the user presses `esc` on the related screen
- **THEN** the screen that opened it returns with its previous selection

#### Scenario: No related notes

- **WHEN** the related list is empty
- **THEN** the screen says that no related notes were found and `esc` returns

#### Scenario: No citation selected

- **WHEN** `R` is pressed with no citation selected in the transcript
- **THEN** nothing opens and nothing is said

#### Scenario: Lookup failure

- **WHEN** the related lookup fails
- **THEN** the screen says why, allows `esc` to return, opens no model, and writes nothing

#### Scenario: Hints name the key

- **WHEN** the transcript or source view hints have room for the action
- **THEN** they include `R related`

### Requirement: Related source view

`enter` on a related row SHALL open its passage in the source view with no citation number and no citation-only actions: editing and scrolling remain, `R` and copy do nothing, and `esc` returns to the related list. `R` in a source view opened from the contents screen SHALL do nothing.

#### Scenario: Source view from a related row

- **WHEN** a related row is opened in the source view
- **THEN** the view shows its passage without a citation number, `e` edits and scrolling works, `R` and copy do nothing, and `esc` returns to the related list

#### Scenario: Contents-opened source view

- **WHEN** the source view was opened from the contents screen and the user presses `R`
- **THEN** nothing opens and nothing is said

### Requirement: Related command

`idxr related` SHALL accept `--workspace`, `--json`, required `--path`, and optional `--kind`, `--heading`, `--first-line`, `--last-line`, `--page`, `--char-start`, and `--char-end`. It SHALL refuse `--folder` and a positional argument and ignore `IDXR_FOLDER`. The text form prints one related note per line with path, locator, and section; notices and the no-related line go to standard error; `--json` writes only the related document. It SHALL open no model, run no indexing, and send nothing.

#### Scenario: Text output and notices

- **WHEN** `idxr related --path notes/plan.md --first-line 5` finds related notes
- **THEN** standard output holds one line per related note in rank order with its path, locator, and section when present, and notices go to standard error

#### Scenario: JSON output

- **WHEN** `idxr related --json --path notes/plan.md --first-line 5` succeeds
- **THEN** standard output holds only one related document

#### Scenario: No related notes

- **WHEN** the source passage is valid and no related passage qualifies
- **THEN** the status is 0, the text form prints no row and says so on standard error, and the JSON form writes an empty `related` list without a text notice

#### Scenario: Workspace selects

- **WHEN** `--workspace work` is given
- **THEN** the work workspace's index and effective settings are used and the active workspace is unchanged

#### Scenario: Folder and positional argument are refused

- **WHEN** `--folder` or a positional argument is given
- **THEN** the status is 2, no related lookup runs, and no row is printed

#### Scenario: Folder variable is ignored

- **WHEN** `IDXR_FOLDER` is set with `--workspace work`
- **THEN** the variable is ignored and the work workspace's folder and effective relevance floor are used

#### Scenario: Locator errors

- **WHEN** `--path` is missing, no locator field is given, a locator value is invalid, or multiple passages match
- **THEN** the status is 2 and no related lookup runs

#### Scenario: Runtime failures

- **WHEN** the workspace is unknown, no passage matches, or the index cannot be used
- **THEN** the status is 1 and the text form names the failure on standard error while the JSON form writes a failure document

#### Scenario: No model or index run

- **WHEN** the command runs on a workspace with an unconfirmed remote model or a stale folder
- **THEN** it runs without confirming, sending, or indexing
