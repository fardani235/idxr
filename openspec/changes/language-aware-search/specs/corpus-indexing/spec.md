# Spec Delta

## ADDED Requirements

### Requirement: The keyword index uses the selected tokenizer

The keyword index SHALL use the configured tokenizer: the English stemmer
(`porter unicode61` with diacritics removed), plain `unicode61` with diacritics
removed, or `trigram` with case ignored. The tokenizer SHALL be recorded with
the index. A query SHALL be built for the recorded tokenizer, not for the
current setting. The English stop words SHALL be dropped only for the English
tokenizer, and a trigram unit shorter than three characters SHALL not be used.

#### Scenario: The English default is unchanged

- **WHEN** the tokenizer is `english`
- **THEN** a query for `decide` finds a note containing `decided`, as before

#### Scenario: Another language matches its own words

- **WHEN** the tokenizer is `unicode` and an Indonesian note contains `harga`
- **THEN** a query for `harga` returns that note

#### Scenario: A trigram matches a substring

- **WHEN** the tokenizer is `trigram` and a note contains `harga`
- **THEN** a query for `arga` returns that note

#### Scenario: A short trigram unit is not used

- **WHEN** the tokenizer is `trigram` and every query word is shorter than
  three characters
- **THEN** no keyword match is returned for that question

#### Scenario: The index answers until the next run

- **WHEN** `search.tokenizer` changes and `ask --no-index` runs before any
  indexing run
- **THEN** the query uses the tokenizer recorded in the index, and the next
  indexing run rebuilds for the new setting

### Requirement: Changing the tokenizer rebuilds the keyword index

Changing `search.tokenizer` SHALL cause the next indexing run to rebuild the
full-text table from the stored passages, without reading the folder again or
computing embeddings. The drop, the create, the trigger creation, the rebuild,
and the recorded tokenizer SHALL happen in one transaction. The file, passage,
and vector counts SHALL stay as they were. The run SHALL report that the
keyword index was rebuilt.

#### Scenario: The stored passages are not read again

- **WHEN** the tokenizer changes and the index is updated
- **THEN** every file is reported unchanged, no file is indexed, the passages
  and vectors stay the same, and only the full-text table is rebuilt

#### Scenario: The new tokenizer is used

- **WHEN** the keyword index was rebuilt for `trigram`
- **THEN** the next question uses the trigram query, and `idxr doctor` names
  that tokenizer

#### Scenario: A reader during the rebuild

- **WHEN** `ask --no-index` reads the index while the keyword index is being
  rebuilt
- **THEN** it answers from the old keyword index or the new one, and never
  fails because the table is missing

#### Scenario: A rebuild that fails

- **WHEN** the transaction that rebuilds the keyword index fails
- **THEN** the old table and the old recorded tokenizer remain, and the next
  question still works
