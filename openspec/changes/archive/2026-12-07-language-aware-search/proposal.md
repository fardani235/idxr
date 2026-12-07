# Proposal

## Why

The keyword index is fixed to the English Porter stemmer. A note in Indonesian
is indexed with English stemming and matches only the exact word forms that
survive it. There is no way to choose plain `unicode61` for a language whose
words should not be stemmed, or `trigram` for substring and affix matching.
The tokenizer is part of the full-text table, so the choice has to be a
setting and the keyword index has to be rebuilt when it changes.

## What Changes

- Add `search.tokenizer` with three values:
  - `english` (the current default): `porter unicode61 remove_diacritics 2`;
  - `unicode`: `unicode61 remove_diacritics 2`, no stemming;
  - `trigram`: `trigram case_sensitive 0`, substring matching.
- The configuration reaches the setting with `--tokenizer` and
  `IDXR_TOKENIZER`, shows it in `idxr config`, and writes it with
  `idxr config set`. An unknown value is rejected.
- The keyword index records the tokenizer it was built with. Changing the
  setting rebuilds only the full-text table from the stored passages; files
  are not read again and vectors are not embedded again. The drop, the
  create, the rebuild, and the recorded value happen in one transaction.
- The query builder follows the recorded tokenizer: English stop words are
  dropped only for the English stemmer; a trigram term shorter than three
  characters is not used; phrases are kept.
- The schema version rises to 3 with a non-destructive step that keeps every
  stored file, passage, and vector and records `english` for an index that
  predates the setting. A newer build's index is still refused, as before.
- `idxr index --json` reports the tokenizer and whether this run rebuilt the
  keyword index; `idxr doctor` names the tokenizer in the index line; a
  result line on standard error says when the keyword index was rebuilt.
- The setup screen names the tokenizer and leaves it untouched when the other
  choices are saved.
- Existing indexes keep the English tokenizer and are not rebuilt until the
  setting changes.

Out of scope: language detection, a different tokenizer per file, stemming for
languages other than English, and any change to chunking, embeddings, or
ranking weights.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `corpus-indexing`: the keyword index uses the selected tokenizer, records it,
  and a change rebuilds it in one transaction from the stored passages.
- `configuration`: `search.tokenizer` is a setting, with its default, flags,
  environment variable, and validation.
- `diagnostics`: the doctor names the keyword tokenizer.
- `headless-commands`: the index document and a standard-error result line
  report the tokenizer and a keyword-index rebuild.
- `cited-chat`: the setup screen names the tokenizer and preserves it.

## Impact

- New `internal/tokenizer` (the three tokenizers, parsing, and the SQLite
  `tokenize=` option string).
- `internal/settings`: `Settings.Tokenizer` and its validation; it is
  deliberately not part of `ChunkFingerprint`.
- `internal/index`: the full-text table is created from the tokenizer, the
  tokenizer is recorded in `meta`, the keyword index is rebuilt in one
  transaction, and the schema version rises to 3 with a preserving step;
  `Settings`, `Summary`, and the indexer follow.
- `internal/search`: `BuildMatch` takes the tokenizer; the engine reads the
  recorded tokenizer.
- `internal/config` and `cmd/idxr/config.go`: the setting, flags, environment,
  show, set, and flag help.
- `cmd/idxr/index.go`, `internal/doctor`, `internal/tui`, and the README:
  reporting, the preserved setup value, and the recorded screens.
- The stored files, passages, and vectors are unchanged; only the full-text
  table definition changes, and only when the setting differs from the
  recorded tokenizer.
