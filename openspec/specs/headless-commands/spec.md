# headless-commands Specification

## Purpose

Runs indexing and questions without a terminal, with output and an exit status
a script can rely on, while keeping the safety rules of the interactive
interface.

## Requirements
### Requirement: Non-interactive entry points

The tool SHALL run `index`, `ask`, `related`, `sessions`, `web`, `google`, `db`,
`contents`, `watch`, and `cache` without a terminal and SHALL keep the current
interactive behavior when none is named. The commands SHALL read the same
configuration file as the interactive interface and SHALL NOT modify it, except
`cache`, which uses the cache directory and needs no configuration, `google
setup`, which writes the client ID and account, and `db setup`, which writes
the database connection.

#### Scenario: Commands run without a terminal

- **WHEN** `index`, `ask`, `related`, `sessions`, `web`, `google`, `db`,
  `contents`, `watch`, or `cache` runs with no terminal attached
- **THEN** it runs without drawing a screen, except `google setup`, which exits
  2 and asks for a terminal

#### Scenario: Database setup without a terminal

- **WHEN** `db setup` runs with no terminal, the connection values given by
  flags or variables, and `IDXR_DB_PASSWORD` set
- **THEN** it verifies the connection, writes the settings, and exits without
  drawing a screen

#### Scenario: The cache command without a configuration

- **WHEN** `cache list` runs with no configuration file
- **THEN** it reports the cache entries and exits 0

#### Scenario: The interactive default is unchanged

- **WHEN** the tool starts with no subcommand
- **THEN** the interactive interface opens as before, including the folder
  argument and `--setup`

### Requirement: Index command

The `index` command SHALL update the index for the selected workspace's
folder, or for a folder named for one run by `--folder`, `IDXR_FOLDER`, or the
only argument. `--workspace` or `IDXR_WORKSPACE` selects the workspace; the
active one is the default. It SHALL print a summary with the file, passage,
read, unchanged, and removed counts and the problem count, and SHALL list each
file with a problem on standard error with its reason.

#### Scenario: Summary and problems

- **WHEN** a folder holds two notes and one PDF without a text layer
- **THEN** the summary reports the two notes, lists the PDF with its reason on
  standard error, and the status is 0
#### Scenario: Second run is incremental

- **WHEN** the command runs twice with no file change between the runs
- **THEN** the second summary reports both files as unchanged

#### Scenario: Folder override is not saved

- **WHEN** `--folder` names another folder
- **THEN** that folder is indexed and the configuration file is unchanged

#### Scenario: A workspace is selected

- **WHEN** `--workspace` names a workspace
- **THEN** that workspace's folder is indexed and the configuration file is
  unchanged

### Requirement: Ask command

The `ask` command SHALL answer one question. The question SHALL be its
argument, or standard input when the argument is absent; when standard input is
a terminal and no argument is given, the command SHALL fail as a usage error.
It SHALL retrieve passages, use the configured chat model, and print the answer
followed by a numbered citation list. With `--session <id>` it SHALL continue that
stored conversation and save the exchange; without it, it SHALL write nothing to
the session store.

#### Scenario: Answer with a citation

- **WHEN** a question is given and the model answers with one citation
- **THEN** the answer and one numbered citation are printed

#### Scenario: Question from a pipe

- **WHEN** the question is written to standard input and no argument is given
- **THEN** that text is used as the question

#### Scenario: No chat model

- **WHEN** no chat model is configured
- **THEN** the command exits 1 with a message that names the setup screen

#### Scenario: A session is continued

- **WHEN** `--session` names a stored conversation
- **THEN** the answer uses its exchanges and the new exchange is appended to it

### Requirement: Ask uses a current index

By default `ask` SHALL bring the index up to date before it retrieves, with
progress on standard error. With `--no-index` it SHALL use the index as it is,
and SHALL fail when no index exists for the folder.

#### Scenario: Missing index without --no-index

- **WHEN** the folder was never indexed and `ask` runs without `--no-index`
- **THEN** the folder is indexed first and the question is answered

#### Scenario: Missing index with --no-index

- **WHEN** the folder was never indexed and `--no-index` is given
- **THEN** the command exits 1 and says that no index exists

### Requirement: Question input is bounded and clean

The `ask` command SHALL accept a question of 1 to 2000 characters. Control
characters other than newline and tab, and invisible direction marks, SHALL be
removed before the question is searched for, sent to the model, or written. An
empty question, or one longer than the limit, SHALL be a usage error. Standard
input SHALL be read to at most 64 KiB.

#### Scenario: Empty or too long

- **WHEN** the question is empty, or holds more than 2000 characters
- **THEN** the status is 2 and no question is asked

#### Scenario: Control characters are removed

- **WHEN** the question holds a control character or a direction override
- **THEN** the question that is searched for, sent, and written holds neither

#### Scenario: Standard input is bounded

- **WHEN** standard input holds more than 64 KiB
- **THEN** the status is 2 and no question is asked

### Requirement: A broken stream is a failure

An answer stream that ends with an error after some text SHALL be reported as
a failure with status 1. The partial answer SHALL be written only in the JSON
document; in the text form standard output SHALL stay empty.

#### Scenario: The stream breaks after some text

- **WHEN** the answer stream ends with an error after two sentences
- **THEN** the status is 1, standard output is empty, and the JSON document
  holds the partial answer

### Requirement: Machine-readable output

With `--json`, each command except `watch` SHALL write exactly one JSON document
to standard output; `watch` SHALL write one JSON object per line for its events.
Each SHALL carry `version` 1 and `command`. An `index` document SHALL carry the
folder, counts, problems, warning, and cancelled flag. An `ask` document SHALL
carry the question, outcome, search mode, answer, citations with location,
warnings, and model. A failure SHALL still produce a document with `error` set
and a non-zero status.

#### Scenario: Index document

- **WHEN** `index --json` completes
- **THEN** standard output holds one document with the counts and an empty
  `error` field

#### Scenario: Ask document carries citations

- **WHEN** `ask --json` answers
- **THEN** each citation carries the path, the locator, the heading, and the
  passage text

#### Scenario: Watch event stream

- **WHEN** `watch --json` emits ready, run, error, or stopped events
- **THEN** standard output holds one JSON object per event instead of one
  document, each carrying `version` 1 and `command`

#### Scenario: Failure is still a document

- **WHEN** a command fails and `--json` is given
- **THEN** the document or watch event carries `error` and the status is
  non-zero

#### Scenario: Success has an empty error field

- **WHEN** a command succeeds
- **THEN** `error` is empty

#### Scenario: Failure names the cause

- **WHEN** the status is not 0
- **THEN** `error` names the cause

### Requirement: Two runs on one folder do not damage each other

A run that writes the index SHALL be serialised with any other writer, a run
that only reads SHALL NOT wait for a writer, and a rebuild SHALL wait for a
writer before it removes the index. A run that waits SHALL be interruptible.

#### Scenario: Writers overlap

- **WHEN** two index runs start on one folder together
- **THEN** both finish and the final index is consistent

#### Scenario: A reader does not wait

- **WHEN** `ask --no-index` reads while an index run writes
- **THEN** it answers from the index as it was

#### Scenario: A rebuild waits

- **WHEN** a rebuild is needed while an index run writes
- **THEN** it waits for that run and then replaces the index

### Requirement: An error never carries the API key

An error from a backend SHALL NOT contain the configured API key, whether the
error arrives as an HTTP status or inside a streamed event.

#### Scenario: The backend quotes the key

- **WHEN** a backend quotes the Authorization header in an error body or a
  streamed event
- **THEN** the message says the key was removed and never holds the key

### Requirement: Standard output stays machine-readable

Progress, warnings, and error text SHALL be written to standard error. Standard
output SHALL carry only the answer and its citations, the index summary, the
mail summary, the sessions list or record, the web summary or status, the
google summary or status, the db summary or status, the contents tree or
document, the related rows or document, the cache summary or document, the
watch event stream, or the JSON document.

#### Scenario: Progress goes to standard error

- **WHEN** indexing, a mail sync, a web sync, a google sync, a db sync, or a
  watch run reports progress
- **THEN** the lines appear on standard error; standard output is empty for a
  JSON-mode command except `watch`'s JSON event lines and for `watch` in text
  mode, and holds the summary in text mode for the other commands

#### Scenario: The contents tree is the answer

- **WHEN** `idxr contents` runs in text mode
- **THEN** standard output holds the tree and standard error holds nothing but
  a warning or an error

#### Scenario: The related result is the output

- **WHEN** `idxr related` runs in text mode or with `--json`
- **THEN** standard output holds only the related rows or the related document,
  and notices and errors go to standard error

#### Scenario: The watch events are the output

- **WHEN** `idxr watch --json` reports a ready, run, or stopped event
- **THEN** standard output holds one JSON object per line and standard error
  holds only diagnostics

### Requirement: Exit status

The commands SHALL exit 0 on success, 1 on a runtime failure, 2 on a usage
error, 3 when `ask` finds no passage or no room for one, and 128 plus the
signal number when interrupted. A model failure without answer text SHALL exit
1. A partial answer that was cut off by the size limit SHALL exit 0.

#### Scenario: Usage error

- **WHEN** an unknown flag or an empty question is given
- **THEN** the status is 2

#### Scenario: Nothing found

- **WHEN** the question matches no passage, or no passage fits the model's
  context window
- **THEN** the status is 3 and standard output is empty

#### Scenario: Interrupted

- **WHEN** indexing is interrupted with SIGINT
- **THEN** the status is 130

### Requirement: Safety rules in non-interactive use

Non-interactive runs SHALL apply the folder rules and SHALL NOT write inside
the indexed folder, except for the managed source folders of a source command
and the hidden files they own, and except `cache`, which names an index and
whose folder may be gone. A run SHALL refuse a configuration whose data-egress
choices were not confirmed on this machine, naming the setup screen in the
message, except a command that sends no note to a model: a source command,
`contents`, or `related`.

#### Scenario: Unconfirmed remote endpoint

- **WHEN** a run that is not a source, contents, or related command uses a
  configuration that sends data off the machine and that choice was not
  confirmed here
- **THEN** the run refuses and exits 1

#### Scenario: Folder contains the cache

- **WHEN** the folder contains idxr's cache or configuration directory
- **THEN** the command refuses and names the folder

#### Scenario: A source command with an unconfirmed model

- **WHEN** `web sync`, `google sync`, or `db sync` runs on a workspace whose
  remote model was never confirmed
- **THEN** it runs, because the source sends no note to a model

#### Scenario: A contents run with an unconfirmed model

- **WHEN** `idxr contents` runs on a workspace whose remote model was never
  confirmed
- **THEN** it runs and sends nothing, because it opens no model

#### Scenario: A related run with an unconfirmed model

- **WHEN** `idxr related` runs on a workspace whose remote model was never
  confirmed
- **THEN** it runs and sends nothing, because it opens no model

#### Scenario: A source writes its folder

- **WHEN** a source command writes a page, a document, or a database description
- **THEN** the only change in the indexed folder is its managed source folder
  and the hidden files it owns

#### Scenario: The cache names a missing folder

- **WHEN** `cache remove` names a folder that no longer exists
- **THEN** it runs, because it names an index and not a corpus

### Requirement: Interruption

An interruption SHALL cancel the work in progress and leave the previous index
usable. A cancelled `index` run SHALL write the cancellation to standard error,
SHALL carry `cancelled` true in its JSON document, and SHALL exit with 128 plus
the signal number.

#### Scenario: Cancelled index is still usable

- **WHEN** `index` receives SIGINT part way through a folder
- **THEN** a later query still answers from the previous index and the status
  is 130

### Requirement: The index document carries the sizes

With `--json`, an `index` document SHALL also carry `index_bytes`,
`vector_bytes`, and `maintained`. The sizes SHALL be measured after the run,
and `maintained` SHALL say whether the analysis and the full-text
optimisation ran.

#### Scenario: The sizes are present

- **WHEN** `index --json` completes
- **THEN** the document holds the index size, the vector size, and the
  maintenance marker

#### Scenario: The sizes are after compaction

- **WHEN** maintenance compacted the database
- **THEN** the reported index size is the size after compaction and
  `maintained` is true

### Requirement: The index document carries the vector index

With `--json`, an `index` document SHALL also carry `vector_index` (the kind
selected for the current index), `vector_index_bytes` (its estimated memory),
and `vector_build_ms` (the build time of the approximate index, zero when none
was built).

#### Scenario: An approximate index was built

- **WHEN** an indexing run builds the approximate index
- **THEN** the document names it, the estimated memory, and the build time

#### Scenario: An exact index needs no build

- **WHEN** the run selects an exact scan
- **THEN** the document names the scan, its estimated memory, and a build time
  of zero

### Requirement: The ask document carries the prompt cost

With `--json`, an `ask` document SHALL also carry `prompt_tokens`,
`context_tokens`, `answer_tokens`, `sources_used`, and `sources_dropped`. The
token counts SHALL be estimates when the model has no local tokenizer.

#### Scenario: The cost is in the document

- **WHEN** `ask --json` answers
- **THEN** the document holds the prompt tokens, the window, the answer
  reserve, and the used and dropped passage counts

### Requirement: The mail command

The tool SHALL run `idxr mail setup`, `idxr mail sync`, and `idxr mail status`
without a terminal. `mail sync` SHALL write one summary to standard output and
progress to standard error; `--quiet` SHALL silence progress. Without a
terminal, `mail setup` SHALL read the password from `IDXR_MAIL_PASSWORD`.

#### Scenario: A sync summary

- **WHEN** `idxr mail sync` finishes
- **THEN** standard output holds the counts and the folder, and standard error
  holds the progress lines

#### Scenario: Quiet

- **WHEN** `idxr mail sync --quiet` runs
- **THEN** standard error holds no progress lines, and the summary is still
  written

#### Scenario: Setup without a terminal

- **WHEN** `idxr mail setup` runs with no terminal and `IDXR_MAIL_PASSWORD` is set
- **THEN** it completes without drawing a screen

#### Scenario: A usage error

- **WHEN** an unknown subcommand or an unknown flag is given to `idxr mail`
- **THEN** the status is 2

### Requirement: The mail document

With `--json`, `mail sync` SHALL write one document with `version`, `command`,
`action`, `ok`, `address`, `folder`, `fetched`, `skipped`, `removed`, `failed`,
`bound`, `dry_run`, `problems`, and `error`. `mail status` SHALL write one with
`version`, `command`, `action`, `ok`, `address`, `folder`, `last_sync`,
`last_error`, `messages`, `problems`, and `error`. `mail setup` SHALL write one
with `version`, `command`, `action`, `ok`, `address`, `folder`, `problems`, and
`error`.

#### Scenario: The sync document

- **WHEN** `idxr mail sync --json` runs
- **THEN** standard output holds one document with the counts, the bound, and
  the folder, and nothing else

#### Scenario: The status document

- **WHEN** `idxr mail status --json` runs
- **THEN** standard output holds one document with the last sync, the last
  error, and the message count

#### Scenario: The setup document

- **WHEN** `idxr mail setup --json` runs
- **THEN** standard output holds one document with the address and folder

### Requirement: The mail flags

`mail sync` SHALL support `--dry-run`, which reports what would change without
writing; `--since DATE`, which bounds the messages fetched; `--all`, which
clears that bound and fetches older mail; and `--yes`, which skips the
large-sync question. `mail sync` SHALL NOT take the `--folder` flag; its
output folder is `mail.folder`.

#### Scenario: A dry run

- **WHEN** `idxr mail sync --dry-run` runs
- **THEN** it reports the messages it would fetch and remove, and the mail
  folder is unchanged

#### Scenario: The bound is lifted

- **WHEN** `idxr mail sync --all` runs after a `--since` run
- **THEN** the older messages that were not written are fetched

#### Scenario: No folder flag

- **WHEN** `idxr mail sync --folder X` runs
- **THEN** the status is 2

### Requirement: Mail exit status

For `mail`, the tool SHALL exit 0 on success, on nothing new, and when a
large-sync question is declined; 1 on an authentication, network, disk, or
state failure, or when the account is not configured; 2 on a usage error or a
large sync without a terminal and without `--yes`; and 128 plus the signal
number when interrupted, 130 for SIGINT.

#### Scenario: Nothing new

- **WHEN** a sync finds no message to fetch or remove
- **THEN** the status is 0

#### Scenario: The question is declined

- **WHEN** the user declines the large-sync question
- **THEN** nothing is fetched, and the status is 0

#### Scenario: A large sync without a terminal

- **WHEN** the sync would fetch more than 20,000 messages, there is no terminal,
  and `--yes` is not given
- **THEN** the run refuses, fetches nothing, and the status is 2

#### Scenario: Authentication fails

- **WHEN** the server rejects the app password
- **THEN** the status is 1, and the message names the app password

#### Scenario: Not configured

- **WHEN** `idxr mail sync` runs with no mail address configured
- **THEN** the status is 1, and the message names `idxr mail setup`

#### Scenario: Interrupted

- **WHEN** SIGINT arrives during a sync
- **THEN** the run stops and the status is 130

### Requirement: Mail status

`idxr mail status` SHALL report the configured address, the mail folder, the
time of the last successful sync, the last error, and the number of messages
written. With `--json` it SHALL write the status document.

#### Scenario: The last sync is shown

- **WHEN** a sync has run
- **THEN** the status names the address, the folder, the last sync time, and
  the message count

#### Scenario: The last error is shown

- **WHEN** the last run failed after an earlier success
- **THEN** the status shows the earlier sync time and the later error

#### Scenario: No sync has run

- **WHEN** the address is configured and no sync has run
- **THEN** the status says so, and the exit status is 0

#### Scenario: Not configured

- **WHEN** no mail address is configured
- **THEN** the status is 1, and the message names `idxr mail setup`

### Requirement: The index document carries the keyword tokenizer

With `--json`, the `index` document SHALL carry `tokenizer`, the tokenizer the
run used, and `keyword_rebuilt`, whether this run rebuilt the full-text table.
The text summary SHALL stay one sentence. A result
line on standard error SHALL say when the keyword index was rebuilt, and
`--quiet` SHALL NOT hide it.

#### Scenario: The tokenizer is in the document

- **WHEN** `idxr index --json` finishes
- **THEN** the document names the tokenizer and whether the keyword index was
  rebuilt

#### Scenario: A rebuild is in the result line

- **WHEN** a run changes the tokenizer
- **THEN** standard error says the keyword index was rebuilt for it, and the
  summary sentence is unchanged

#### Scenario: A run that fails after it starts

- **WHEN** the run ends after it starts and before it reads the folder
- **THEN** the document still names the tokenizer from the configuration

### Requirement: The index document carries the embedding estimate

With `--json`, the `index` document SHALL carry an `embedding` object with
`passages`, `tokens`, `seconds`, `cost_usd`, `price_per_million`, and `remote`;
`seconds` is 0 when the time is unknown, and `cost_usd` and
`price_per_million` are 0 when no cost is shown. A result line on standard
error SHALL state the estimate before the first embedding request, and
`--quiet` SHALL NOT hide it.

#### Scenario: The estimate is in the document

- **WHEN** `idxr index --json` embeds passages
- **THEN** the document names the passages, tokens, seconds, cost, price, and
  whether the backend is remote

#### Scenario: The line comes before the requests

- **WHEN** a run is about to embed
- **THEN** the estimate is written before the first request, and before the
  first "embedded ... of ..." progress line

#### Scenario: Quiet keeps the estimate

- **WHEN** `idxr index --quiet` is about to embed
- **THEN** the estimate is still written, and the progress lines are not

#### Scenario: Nothing to embed

- **WHEN** every passage already has a vector
- **THEN** no estimate line is written, and the document's `embedding` value
  is null

#### Scenario: Ask estimates its re-embed

- **WHEN** `ask` brings the index up to date and passages must be embedded
- **THEN** the estimate is written before the first request, as `index` writes
  it

### Requirement: The ask document reports re-ranking

With `--json`, an `ask` document SHALL carry `reranked`, whether the re-ranking
call ran successfully, and `rerank_notice`, a short reason code when it did
not: `timeout`, `failed`, or `unreadable`. The notice SHALL be empty when the
call ran, and both fields SHALL be present whether re-ranking is off or on.

#### Scenario: Re-ranking is off

- **WHEN** `ask --json` answers with re-ranking off
- **THEN** the document says it did not re-rank, and the notice is empty

#### Scenario: Re-ranking runs

- **WHEN** `ask --json` answers with re-ranking on and the call succeeds
- **THEN** the document says it re-ranked, and the notice is empty

#### Scenario: Re-ranking falls back

- **WHEN** the call fails, times out, or returns an unreadable answer
- **THEN** the answer uses the fused order, `reranked` is false, and the
  notice is the matching code

### Requirement: The ask document carries the filters

With `--json`, an `ask` document SHALL carry `filters` with the active
`folder`, `file`, `kind`, `heading`, `section`, `after`, and `before` values,
each an empty list or string when not set; `after` and `before` are
`YYYY-MM-DD` strings. `question` SHALL keep the text the user typed.

#### Scenario: The document names the filters

- **WHEN** `ask --json` answers a question with a filter
- **THEN** the document's `filters` object holds the values that were applied

#### Scenario: A file and a section are reported

- **WHEN** `ask --json` answers a question with `file:notes/plan.md` and
  `section:"Pricing / Decision"`
- **THEN** the document's `filters.file` and `filters.section` hold those
  values

#### Scenario: No filters

- **WHEN** the question carries no filter
- **THEN** every `filters` value is an empty list or string

### Requirement: A filter is reported or refused before the model

The text form SHALL write one line naming the active filters whenever a filter
was applied, including a question that found nothing or had no model, and
`--quiet` SHALL NOT hide it. With `--json` the same line SHALL be written to
standard error. An invalid filter, or filters alone, SHALL be refused with
exit status 2 before any search or model call, with the filter named.

#### Scenario: The text form says what was applied

- **WHEN** `ask` answers a filtered question in text form
- **THEN** one line on standard error names the active filters

#### Scenario: An invalid filter stops the question

- **WHEN** the question carries an invalid filter
- **THEN** the run exits 2 before any search or model call, and the message
  names the filter

#### Scenario: Filters alone are refused

- **WHEN** the question holds filters and no other word
- **THEN** the run exits 2, and the message asks for a question

### Requirement: ask can write its answer to a file

`ask --out FILE` SHALL write the answer in the export form after it is
complete, and SHALL still write the answer to standard output, or the JSON
document with `--json`. A question with no answer SHALL write no file and keep
its status. A write failure SHALL leave standard output and the document
intact, carry the error in the document, and exit 1.

#### Scenario: The answer is added to a file

- **WHEN** `ask --out answer.md` answers
- **THEN** the answer is on standard output and the Markdown form is in the
  file

#### Scenario: JSON and a file

- **WHEN** `ask --json --out answer.md` answers
- **THEN** the JSON document is on standard output and the Markdown form is in
  the file

#### Scenario: No answer

- **WHEN** the question ends without an answer
- **THEN** no file is written, and the usual status is returned

#### Scenario: The write fails

- **WHEN** the file cannot be written
- **THEN** the answer is still on standard output, the document carries the
  error, and the status is 1

### Requirement: The output file is checked before the index run

The destination of `--out` SHALL be refused when it lies inside the indexed
folder, and when it exists unless `--force` is given. Both checks SHALL run
after the folder is resolved and before any indexing run or model call. A
destination that is a directory, a device, a pipe, or a path ending in a
separator SHALL be a usage error. `--force` without `--out`, an empty `--out`,
and `--out -` SHALL be usage errors.

#### Scenario: The destination is inside the folder

- **WHEN** `--out` names a path inside the indexed folder
- **THEN** the run is refused before the index run or the model, and the
  message names the folder

#### Scenario: The file exists

- **WHEN** the destination exists and `--force` is not given
- **THEN** the run is refused before the index run or the model, and the
  message says the file exists

#### Scenario: Overwrite

- **WHEN** the destination exists and `--force` is given
- **THEN** the file is replaced after the answer

#### Scenario: A flag without its partner

- **WHEN** `--force` is given without `--out`, or `--out` is empty
- **THEN** the status is 2

#### Scenario: A destination that is not a file

- **WHEN** `--out` names a directory, a device, a pipe, or a path ending in a
  separator
- **THEN** the status is 2 and nothing is written

#### Scenario: Standard output as a path

- **WHEN** `--out` is `-`
- **THEN** the status is 2, because the flag does not write to standard output

### Requirement: The ask document carries the session

With `--json`, an `ask` document SHALL carry `session`, the id of the
conversation the exchange was added to, and an empty string when the run did
not use a session.

#### Scenario: A stored exchange names its session

- **WHEN** `ask --session <id> --json` runs
- **THEN** the document's `session` is the id

#### Scenario: A one-shot run names none

- **WHEN** `ask --json` runs without `--session`
- **THEN** the document's `session` is empty
