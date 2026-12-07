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

### Requirement: A quoted trigram search keeps punctuation

With the `trigram` tokenizer, a quoted part of a question SHALL be searched as
written, with punctuation kept and runs of whitespace folded to one space, so
an exact identifier or part number can be found. An unquoted part SHALL still
be split into words at punctuation. A quoted part shorter than three
characters SHALL not be used.

#### Scenario: A quoted identifier matches exactly

- **WHEN** the tokenizer is `trigram` and a note contains `v1.2.3`
- **THEN** a question for `"v1.2.3"` returns that note, and not a note that
  only shares its fragments

#### Scenario: An unquoted identifier is split

- **WHEN** the tokenizer is `trigram` and the question is `pkg/module.Run`
  without quotes
- **THEN** `pkg`, `module`, and `Run` are searched as separate terms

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

### Requirement: The recorded tokenizer is read with the keyword index

The recorded tokenizer and the keyword index SHALL be read together, so a
query is never built for one tokenizer and run against the index of another.
A recorded tokenizer that is not `english`, `unicode`, or `trigram` SHALL fail
the question with a reason that names it, and SHALL NOT be searched by another
tokenizer's rules. The next indexing run SHALL rebuild the keyword index for
the configured tokenizer and record it.

#### Scenario: A rebuild commits while a question is searched

- **WHEN** a keyword rebuild commits after a question read the recorded
  tokenizer and before it searched
- **THEN** the question is searched in the index it read the tokenizer of

#### Scenario: A recorded tokenizer this build does not know

- **WHEN** the index records a keyword tokenizer that is not one of the three
- **THEN** a question fails with a reason that names the recorded value,
  shortened and escaped, and nothing is searched

#### Scenario: An unknown recorded tokenizer is repaired

- **WHEN** the index records a tokenizer this build does not know and the
  index is updated
- **THEN** the keyword index is rebuilt for the configured tokenizer, that
  tokenizer is recorded, no file is read again, and the next question works

### Requirement: An interrupted keyword rebuild changes nothing

A keyword rebuild that is interrupted SHALL leave the old full-text table and
the old recorded tokenizer, and the run SHALL be reported as interrupted.

#### Scenario: A rebuild that is interrupted

- **WHEN** the run is interrupted while the keyword index is being rebuilt
- **THEN** the old table and the old recorded tokenizer remain, questions
  still work, and the next run rebuilds
