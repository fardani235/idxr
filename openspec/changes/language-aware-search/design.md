# Design

## Context

See `proposal.md` for the motivation.

The keyword index is an FTS5 table in the index file:

```sql
CREATE VIRTUAL TABLE chunks_fts USING fts5(
  text, path,
  content='chunks', content_rowid='id',
  tokenize='porter unicode61 remove_diacritics 2'
);
```

The tokenizer is part of the table definition. `internal/search.BuildMatch`
turns a question into quoted FTS5 units joined with `OR`; `Store.SearchKeyword`
orders the matches by `bm25(chunks_fts, 1.0, 0.3)`. The index schema is version
2; `files`, `chunks`, and `vectors` are the stored corpus. The tokenizer is
fixed, so a note in Indonesian is indexed with English stemming.

The bundled driver is `modernc.org/sqlite` v1.64.0, which carries SQLite
3.54.1. That version supports `trigram` and its `case_sensitive` option, so
`tokenize='trigram case_sensitive 0'` is accepted. `remove_diacritics` is
supported by `trigram` as well, but this change does not use it: the trigram
option is chosen for exact characters.

## Goals / Non-Goals

**Goals:**

- Choose the tokenizer for the corpus, and have the query match it.
- Change the tokenizer without reading the folder again or embedding anything.
- Keep the current English behaviour as the default.
- Keep refusing an index written by a newer build.

**Non-Goals:**

- Detecting the language of a note or a folder.
- A different tokenizer per file.
- Stemming for languages other than English.
- Changing chunking, embeddings, fusion, or ranking weights.

## Decisions

### A small tokenizer package

`internal/tokenizer` holds the three values and their SQLite clauses:

```go
type Type string
const (
    English Type = "english" // porter unicode61 remove_diacritics 2
    Unicode Type = "unicode" // unicode61 remove_diacritics 2
    Trigram Type = "trigram" // trigram case_sensitive 0
)
func Parse(s string) (Type, error) // canonical only; "" is an error
func (t Type) String() string
func (t Type) SQL() string         // the text inside tokenize='…'
func (t Type) Valid() bool
```

`SQL` returns a constant chosen from the enum, never built from the setting
text, so an unknown value cannot reach the table definition. The zero value is
`""`, which `Valid` rejects and `Parse` never returns; `settings.Validate` uses
`Valid` so a hand-built `Settings{}` fails before a table is created.

### The setting

`search.tokenizer` is a text setting, default `english`, with
`--tokenizer`/`IDXR_TOKENIZER`, a row in `configFlagsHelp`, and an entry in
`Overrides`. `Config.Normalize` parses it once and stores the canonical string,
rejecting an unknown value with the setting named. `Config.Settings` carries
the parsed value into `settings.Settings.Tokenizer`.

`idxr config` shows it on the search row, next to the mode; `idxr config set`
writes it and leaves the other settings alone. The setup screen starts from the
existing configuration, so `setupModel.result()` already preserves the field;
only a display line is added under the search choices: the current tokenizer
and `idxr config set --tokenizer`.

`config.Default()` sets `Tokenizer: "english"`, and `Config.Settings()` keeps
the tokenizer from `settings.Default()` when `Search.Tokenizer` is empty. This
is not redundant with `Normalize`: the first-run TUI path loads a default
configuration without normalizing it, shows it in the setup screen, and hands
it to the session as it is. Without both defaults the setup line would be
empty, the golden would record an empty name as correct, and the first run
would fail `Settings.Validate`.

Alternative: a `search.language` setting. Rejected: the language name is
ambiguous, and the three behaviours are tokenizer choices, not language
detection.

### The full-text table is created from the setting

The base schema (`meta`, `files`, `chunks`, `vectors`) is separate from the
full-text table. The DDL moves into one function, `ftsSchema(t tokenizer.Type)`,
and `Store.create` runs it in this order, in one transaction: the base tables
(`meta`, `files`, `chunks`, the index and the triggers' target), then
`ftsSchema(English)`, then `vectorIndexSchema`, then the meta rows, including
`meta.search_tokenizer = english`. The order matters because the `chunks_fts`
triggers refer to `chunks`; `vectorIndexSchema` is independent and stays where
it is appended today.

`Open` cannot see a configuration, so a brand-new file always starts with the
English table. The first indexing run rebuilds it when the setting differs;
the corpus is empty at that point, so the rebuild is cheap. This leaves the
`Open` signature and every existing caller unchanged.

`Store.KeywordTokenizer` returns the recorded value, or `English` when the key
is absent, which is what every index written before this change holds. An
unparseable recorded value returns an error that names it, so a question fails
with a real reason rather than searching with the wrong rules; `doctor` reports
the same error. A read error is returned as it is.

### The schema version rises to 3

`SchemaVersion` becomes `"3"` with one non-destructive step:

```go
{To: 3, Apply: func(ctx context.Context, tx *sql.Tx) error {
    return setMeta(tx, MetaSearchTokenizer, tokenizer.English.String())
}}
```

The step touches no row and no table definition; it only records what a
version 2 index already is. The upgrade machinery runs it in the transaction
that also writes the new version, and `checkMigrations` is satisfied because
`Apply` is not nil.

Raising the version keeps the existing guard in `Plan` and `Open`: an index
written by a newer build is refused with `NewerSchemaError`, never opened and
never deleted. Without the bump, an older binary would open a trigram index,
pass the version check, and query it with English rules; the answer would be
wrong, and nothing would say so. That is the whole reason the version exists.

An index that is already version 3 and records `trigram` is refused by a
version 2 build, as intended.

### A changed tokenizer rebuilds only the full-text table

`Indexer.Run` compares `Settings.Tokenizer` with `Store.KeywordTokenizer`
after `syncMeta` and before it walks the folder. When they differ,
`Store.RebuildKeyword(t)` does all of this in **one transaction**:

1. `DROP TRIGGER IF EXISTS chunks_ai` and `chunks_ad`;
2. `DROP TABLE chunks_fts`;
3. create the table and both triggers with `t`;
4. `INSERT INTO chunks_fts(chunks_fts) VALUES('rebuild')`, which fills it from
   the external-content `chunks` table;
5. record `t` in `meta.search_tokenizer`.

No file is read, no passage is rechunked, and no vector is recomputed. The
summary carries `Tokenizer` and `KeywordRebuilt`.

The transaction is not a detail. `ask --no-index` opens the index read-write
and queries `chunks_fts` directly; with separate implicit transactions there
is a window where the table does not exist, and the reader fails with `no such
table: chunks_fts`. `PRAGMA quick_check` does not look at a missing virtual
table, so `doctor` would still call such an index healthy. One transaction
also means a crash or a failed step leaves the old table and the old recorded
tokenizer, and the next question works.

Order matters when the chunk settings and the tokenizer change together:
`syncMeta` may delete every chunk, and that delete runs the old triggers
against the old tokenizer, which is consistent. The table is then recreated
empty and the files are read again into it. The rebuild is therefore never
skipped when `sum.Rebuilt != ""`; skipping would leave the old tokenizer in
place while new chunks are written with the new setting in mind.

Alternative: a full index rebuild. Rejected: it would re-embed the corpus for
a keyword-only change.

`Tokenizer` is deliberately **not** part of `ChunkFingerprint`. The fingerprint
names the values that decide chunk boundaries, and `syncMeta` deletes every
file and chunk when it differs. A tokenizer change alters the table, not the
boundaries; putting it in the fingerprint would re-read and re-embed the whole
corpus and silently break the promise of this change.

### The query follows the recorded tokenizer

`BuildMatch(question, tokenizer.Type)`:

- `english`: the current rules, including the English stop-word list;
- `unicode`: the same quoted terms and phrases, without English stemming and
  without the English stop-word list;
- `trigram`: unquoted text is split into words as for the others, and a
  quoted part is kept as written, punctuation included, because the trigram
  index holds punctuation; that is what makes an exact identifier such as
  `"v1.2.3"` searchable. A quoted or unquoted unit shorter than three runes is
  dropped, because the trigram tokenizer cannot match it. A quoted unit is a
  substring query.

A short trigram unit is rejected when it is added, before the deduplication and
before `maxTerms` truncates the list, so 48 two-character words cannot use up
the term budget and hide a longer word that follows them. If every unit is
dropped the question has no searchable word, and no keyword match is returned;
this is the same answer as a question with no words.

`words()` splits on anything that is not a letter, digit, or mark. That is the
rule for unquoted text under every tokenizer, and for a quoted part under
`english` and `unicode`. A quoted part under `trigram` instead keeps its
punctuation, with runs of whitespace folded to one space. For CJK text one run
of characters is one unit under the word tokenizers: `unicode61` indexes
`この価格` as a single token and does not match `価格`, and `trigram` matches
only a run of three or more characters, so the two-character `价格` matches
neither. The README states this rather than claiming that trigram makes CJK
searchable.

The engine reads the tokenizer from the index (`Store.KeywordTokenizer`) at
query time, not from the configuration. The configuration is the input to the
next indexing run; the index is the authority for the table that exists. This
keeps `ask --no-index` working with the old tokenizer until the next run.

### Reporting

- `idxr index --json` adds `tokenizer` and `keyword_rebuilt`. `Summary.Tokenizer`
  is set at the top of `Run`, so a run that ends after it starts, before it
  reads the folder, still names the configured tokenizer. A run whose index
  cannot be opened has no summary; the document then leaves the field empty.
- A result line on standard error says "The keyword index was rebuilt for the
  trigram tokenizer." It is a warning, beside `rebuildWarning`, so `--quiet`
  does not hide it and `doc.Warning` carries it. The one-sentence stdout
  summary and `TestIndexTextForm` stay as they are.
- The same line is printed when `ask` runs the indexing step that rebuilt the
  keyword index, because that is where the rebuild can also happen.
- The interrupted path prints it too: the rebuild happens before the walk.
- `idxr doctor` names the tokenizer in the index line, read from the index
  without contacting a model.
- The TUI note after indexing says the keyword index was rebuilt and why.
- The recorded screens change and are regenerated: the setup screen gains a
  line, so `internal/tui/testdata/program_keyword.golden`,
  `program_local.golden`, `cmd/idxr/testdata/e2e_keyword.txt`, and
  `cmd/idxr/testdata/e2e_local.txt` are updated with `-update` and the diff is
  read.

### Tokenizer guidance

- `english` is the default and keeps the current behaviour: the Porter stemmer,
  with diacritics removed.
- `unicode` is for a language whose words should not be stemmed by an English
  stemmer, such as Indonesian. It matches tokens exactly after Unicode
  tokenization and diacritic removal.
- `trigram` is for substring and affix matching, and for exact identifiers
  and part numbers when they are quoted. It ignores case but not diacritics,
  and it has no stemming. A quoted identifier keeps its punctuation; an
  unquoted one is split at punctuation, and a piece shorter than three
  characters is dropped. A query shorter than three characters cannot match.
  It stores many more terms than a word index, so a large corpus uses more
  index space and more time to rebuild.

## Decisions made during implementation

These were open when the work started. Each was decided, and is recorded
here, in the delta specifications where it is behaviour, and in the tests.

- **`RebuildKeyword` takes a context.** `Store.RebuildKeyword(ctx, t)`, not
  `RebuildKeyword(t)`. A trigram rebuild of a large corpus takes a while, and
  an interrupt has to stop it. The transaction is opened with the context, so
  an interrupt rolls everything back and the run is reported as interrupted,
  with the old table and the old record in place.
- **The drops are `IF EXISTS`.** The triggers already were; the table is too.
  `syncTokenizer` rebuilds when the table is absent as well as when the
  recorded tokenizer differs, so an index that lost its full-text table is
  repaired by the run instead of failing it. Nothing else changes: it is still
  one transaction, and the doctor fails the index check while the table is
  missing.
- **`ftsSchema` returns an error.** `ftsSchema(t) (string, error)` refuses a
  value that is not a tokenizer, so no caller can create a table from one. The
  clause is a constant chosen by the type; `SQL()` of an unknown value is `""`.
- **The record and the table are read in one read transaction.**
  `Store.SearchKeywordFor(ctx, limit, build)` reads `meta.search_tokenizer`,
  calls `build` with it, and runs the query, all in one transaction. Reading
  the record with `KeywordTokenizer` and then querying would leave a moment in
  which a rebuild commits between the two, and a query built by the English
  rules would run against a trigram table. `Engine.Search` uses it;
  `KeywordTokenizer` stays for the indexer and the doctor. A test commits a
  rebuild from another connection inside `build` and checks that the query
  still runs against the table it was built for.
- **An unknown recorded tokenizer: questions fail, the indexing run repairs.**
  The design said a question fails with a reason. It did not say what the
  indexing run does, and failing there too would leave an index that neither
  command can use, with deleting the file as the only way out. The run
  rebuilds the keyword index for the configured tokenizer: the table is
  replaced whole, so what it was built with does not matter. The doctor
  reports it as a failure of the index check, because questions fail, with
  `idxr index` as the hint. The error is a `*TokenizerError`; the recorded
  value is quoted shortened and escaped, because it comes from a file.
- **A quoted trigram part keeps its punctuation.** `words()` splits at
  punctuation for the word tokenizers, which is right for them. A trigram
  index holds punctuation as characters, so a quoted part is taken as written
  (whitespace folded to one space) instead: `"v1.2.3"` and
  `"pkg/module.Run"` match exactly. A control character is a separator, so a
  NUL cannot end an FTS5 string. Unquoted input is still split, so an
  identifier typed without quotes remains a fragment search; the README says
  to quote it. Keeping punctuation in unquoted text was rejected: a question
  mark or a comma would become part of the unit and change every trigram
  match.
- **`BuildMatch` with a value that is not a tokenizer returns `ok == false`.**
  The engine never passes one. If something else does, there are no rules to
  build by, so there is no expression.
- **`Summary.Tokenizer` is set only for a real tokenizer.** It is set at the
  top of `Run`, before `Validate`, as designed. Settings that fail validation
  because of the tokenizer leave it empty, so text that is not a tokenizer
  name is never carried into a document or a result line. `keywordWarning`
  and the TUI note parse the name again before they print it.
- **A new index with a non-default setting reports the rebuild.** The first
  run on a new index rebuilds the empty table, sets `keyword_rebuilt`, and
  prints the result line. It is cheap, and it is what happened; hiding it
  would make `keyword_rebuilt` mean two things.
- **Where the tokenizer is shown.** `idxr config`: `search  keyword, tokenizer
  english`, before the embedding details. `idxr doctor`: `..., 12 passages,
  english tokenizer`, before the vector index. The setup screen: two detail
  lines and the command on a line of its own, `idxr config set --tokenizer
  NAME`. One wrapped sentence broke the flag across two lines at 80 columns,
  and a command with `english|unicode|trigram` in it is a pipe when pasted.
  The setup screen shows "not set" for text that is not a tokenizer; it never
  draws the text.
- **The stopped path.** `idxr index` prints the result line on the
  interrupted path and on the path of a run that stopped with an error, both
  through the same function as `rebuildWarning`. The rebuild is committed
  before the walk, and neither a cancel nor a failed walk undoes it.
- **`TestConfigHasNoSecretField`.** The test refuses a configuration key
  whose name contains "token". `search.tokenizer` is exempt in the way
  `chat.context_tokens` is, with its own check: the default parses as a
  tokenizer and `Normalize` refuses free text, so the field cannot carry a
  secret through a load or a save.
- **Test seams.** `Store.rebuildStep` (unexported) fails or delays a rebuild
  after a named step, for the rollback, interrupt, and concurrent-reader
  tests. `cmdEnv.beforeIndex` runs just before the indexing run of `index`
  and `ask`, for the run that ends early and the stopped paths.
  `Store.DeleteMetaForTest`, `Store.CheckpointForTest`, and
  `Store.DropKeywordTableForTest` let the doctor's tests leave an index
  without a record or without a full-text table, beside
  `SetMigrationsForTest`. `Store.maintainErr` fails a tidying step without
  damaging the index.
- **Mutation check.** With the rebuild's statements run outside the
  transaction, the concurrent-reader test fails with `no such table:
  chunks_fts` and the rollback test fails at every step. Both pass as built.

## Risks / Trade-offs

- **Trigram size.** The trigram index stores many more terms than the word
  indexes. A large corpus will use noticeably more index space and more time to
  rebuild. It is a deliberate choice for substring matching.
- **Short trigram queries.** A one- or two-character query word contributes
  nothing; if every word is that short, the question returns no passages. The
  README says so.
- **CJK.** Trigram raises the minimum match from the whole unbroken run to
  three characters; it does not make two-character words searchable. Stated in
  the README.
- **A changed setting without an index run.** `ask --no-index` uses the
  recorded tokenizer, not the new setting. The next `index` or the default
  `ask` rebuilds. This is the same rule as other index settings.
- **English stop words for other languages.** They are applied only to the
  English tokenizer, so the other two search more words; the term limit still
  bounds the query.
- **Case and diacritics.** `trigram` ignores case but not diacritics;
  `unicode61` removes diacritics. The README states the difference.
- **Trigram phrases are literal.** A quoted phrase is rebuilt from its words
  with one space between them, and for `trigram` it is a substring. It finds
  the words only where the note has exactly one space between them, not
  across a line break or punctuation. The README says so.
- **The file path is indexed too.** `chunks_fts` has a `path` column, with a
  lower weight. With `trigram`, a substring of a file name matches, as a word
  of the path does with the other two. This is unchanged behaviour seen
  through a new tokenizer.

## Testing

- `internal/tokenizer`: parse, canonical string, the three SQL clauses, an
  unknown value, and the empty value.
- `internal/settings`: `Validate` rejects an empty or unknown tokenizer; the
  fingerprint does not change when only the tokenizer changes.
- Configuration: default, flag, environment, show and set, an unknown value,
  `configFlagsHelp`, and the other settings preserved.
- FTS: a table with each tokenizer; an English stem match under `english`, an
  exact Indonesian word under `unicode`, a substring under `trigram`; a short
  trigram query; the external-content rebuild refills and the triggers still
  fire afterwards.
- Schema: a version 2 index upgrades to 3 in place with its files, passages,
  and vectors, and records `english`; a version 1 index takes both steps; a
  version 4 index is refused. The shipped tests that pin the version number and
  the step count are updated with it.
- Existing tests that count the settings are extended: the overlay map, the
  default configuration, and the empty-tokenizer cases.
- Query builder: phrases, stop words per tokenizer, the three-rune trigram
  minimum, every word too short, a quoted trigram identifier with punctuation,
  the term limit.
- Index: changing the tokenizer rebuilds `chunks_fts` without reading files or
  embedding; `Indexed == 0` and every file unchanged; the counts and vectors
  are unchanged; the meta and summary; a concurrent reader during the rebuild;
  a failed rebuild rolls back; a new index with a non-default setting.
- Command and doctor: the `index --json` keys, the standard-error result line,
  the untouched stdout summary, the doctor line, and the TUI note.
- Verification: `gofmt`, `go vet`, build, `go test ./...`, e2e, race, the
  regenerated goldens, and the OpenSpec validation.
