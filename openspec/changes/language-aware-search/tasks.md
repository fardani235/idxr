# Tasks

## 1. The tokenizer and the setting

- [x] 1.1 Add `internal/tokenizer` with the `english`, `unicode`, and `trigram` types, `Parse`, `String`, `SQL`, and `Valid`. `Parse` returns only a canonical value and rejects `""`; the SQL text is a constant per type. Test parsing, the empty and unknown values, and the three clauses.
- [x] 1.2 Add `search.tokenizer` to the configuration: `Tokenizer: "english"` in `Default()`, canonicalization and validation in `Normalize`, the `Overrides` field, the `overlayFields` entry with `IDXR_TOKENIZER`, the `configFlags` entry with `--tokenizer`, the `configFlagsHelp` section, the `configText` search row, and `config set`. Test the default, flag, environment, unknown value, the flag help, and the other settings preserved, and extend `TestConfigShowsTheSettings` and the overlay map in `overlay_test.go` for the new row and variable.
- [x] 1.3 Add `Settings.Tokenizer`, set it from `Config.Settings`, and make `Settings.Validate` reject an empty or unknown value. `Config.Settings` keeps the tokenizer from `settings.Default()` when `Search.Tokenizer` is empty, so the un-normalized first-run configuration still has one. Update `settings_test.go` for the new field and the empty case, and add a test that `ChunkFingerprint` does not change when only the tokenizer changes.
- [x] 1.4 Show the tokenizer in the setup screen's search detail, with `idxr config set --tokenizer`. Test that `setupModel.result()` keeps the value when the folder or a backend changes.

## 2. The full-text table and the schema

- [x] 2.1 Move the `chunks_fts` and trigger DDL into `ftsSchema(t tokenizer.Type)`; have `Store.create` run the base tables, then `ftsSchema(English)`, then `vectorIndexSchema`, then the meta rows, all in one transaction, including `meta.search_tokenizer = english`. Add `Store.KeywordTokenizer`, returning `english` when the key is absent and an error naming an unparseable value. Test a new index with each tokenizer, an index whose meta key is absent, and a corrupt value.
- [x] 2.2 Raise `SchemaVersion` to `"3"` and add the non-destructive step that records `english`. Test a version 2 index upgrading in place with its files, passages, and vectors intact, a version 1 index taking both steps, and a newer version still refused. Update the shipped tests that pin the number: `TestShippedMigrations` (two steps, `"4"` as newer), `TestNewerIndexIsRefused` (`"4"`, `Build` 3), `TestVersion1IndexUpgradesInPlace` (two steps, version 3), `TestIndexOfAnotherSchemaVersion`, and the doctor's "this build uses" line.
- [x] 2.3 Add `Store.RebuildKeyword(t)`: drop the triggers and the table, create both with `t`, run `INSERT INTO chunks_fts(chunks_fts) VALUES('rebuild')`, and record `t`, all in one transaction. Test the refill, that the triggers still fire afterwards, that a failed step rolls back to the old table and tokenizer, and that a reader during the rebuild answers without an error.
- [x] 2.4 Call the rebuild from `Indexer.Run` after `syncMeta` and before the walk, and never skip it when `sum.Rebuilt != ""`. Carry `Tokenizer` (set at the top of `Run`, so a run that ends after it starts still names it) and `KeywordRebuilt` in `Summary`. Test `Indexed == 0` with every file unchanged, the same passage and vector counts, the recorded tokenizer, and a combined chunk-setting and tokenizer change.

## 3. The query and the engine

- [x] 3.1 Make `BuildMatch` take the tokenizer: English stop words only for `english`; quoted units and `OR` for all three; a trigram unit shorter than three runes is rejected when it is added, before deduplication and before the term limit; a question whose every unit is rejected returns `ok == false`. Test and fuzz all three, including 48 two-character words followed by a longer one.
- [x] 3.2 Make the search engine read `Store.KeywordTokenizer` at query time. Test a query after a tokenizer rebuild, and a query after the setting changed but before any indexing run (`ask --no-index`).
- [x] 3.3 Under `trigram`, keep a quoted part of the question as written, punctuation included, so `"v1.2.3"` and `"pkg/module.Run"` match exactly, and keep unquoted input split at punctuation. Test the expression and the search.

## 4. Reporting and documentation

- [x] 4.1 Add `tokenizer` and `keyword_rebuilt` to the `index --json` document. Add a `keywordWarning` result line on standard error, beside `rebuildWarning`, included in `doc.Warning`, printed on the interrupted path, and printed by `ask` when its indexing step rebuilt the keyword index. Test the document, the line, `--quiet` still showing it, a run that ends after it starts and before it reads the folder (a store closed before the run), that `TestIndexTextForm` still passes unchanged, and update `TestIndexJSON`'s exact key list and values.
- [x] 4.2 Name the tokenizer in the doctor's index line, read from the index without contacting a model. Test the line, an index with no recorded tokenizer, and a corrupt one.
- [x] 4.3 Say in the TUI note after indexing when the keyword index was rebuilt. Update the README: the three tokenizers and when to use each, the `--tokenizer` setting and its row in the flag table, the `config` text example, the `config --json` example, the line that says keyword search stems English words, the in-place rebuild, and the trigram limits (size, three-character minimum, case, diacritics, two-character CJK words).
- [x] 4.4 Regenerate the recorded screens with `go test ./internal/tui -update` and `IDXR_E2E=1 go test ./cmd/idxr -update` (the two TUI goldens and both end-to-end setup screens), then read the diff and confirm only the tokenizer line and note changed.

## 5. Verification

- [x] 5.1 Run `gofmt -l .`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/index ./internal/search ./internal/settings ./internal/tokenizer ./cmd/idxr`.
- [x] 5.2 Run `openspec validate language-aware-search --strict` and `openspec validate --all --strict`.
