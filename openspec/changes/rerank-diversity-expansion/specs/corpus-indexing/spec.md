# Spec Delta

## ADDED Requirements

### Requirement: Each passage names its section

Every stored passage SHALL name the section it came from. A Markdown section
SHALL be one heading's text, and a PDF page SHALL be one section. The index
SHALL store each section's heading path, line or page range, and character
range. An index of an earlier schema SHALL be upgraded by filling the sections
from the passages already stored, without reading a file again or computing a
vector again. The text of a section SHALL be reconstructable from its passages.

#### Scenario: An earlier index is upgraded in place

- **WHEN** an index of schema version 3 is opened by a run that may write
- **THEN** its files, passages, and vectors are unchanged, and every passage
  names a section

#### Scenario: A new file is indexed

- **WHEN** a Markdown file with two headings or a PDF with several pages is
  indexed
- **THEN** each passage names the section of its heading or page, and the
  section holds that heading's path and range

#### Scenario: A section is read back

- **WHEN** the text of a section is requested
- **THEN** it is the text of its passages in order, with the overlap between
  adjacent passages counted once

### Requirement: Retrieval is diverse

Before the prompt is filled, retrieval SHALL keep at most 2 passages from one
section and 3 from one file, and SHALL order the rest by maximal marginal
relevance, using the fused score as relevance and the stored vectors for
similarity. A passage over a cap SHALL not be returned as a source, and SHALL
be reported in the search result's dropped set. A candidate without a stored
vector SHALL contribute no similarity, and its fused rank SHALL still set its
relevance.

#### Scenario: One long section cannot fill the result

- **WHEN** the best passages all come from one section
- **THEN** at most 2 of them are kept, and the next sections fill the rest

#### Scenario: One file cannot fill the result

- **WHEN** the best passages come from several sections of one file
- **THEN** at most 3 of them are kept, and other files fill the rest

#### Scenario: Near-duplicates give way

- **WHEN** two candidates are close in score and close in meaning
- **THEN** the diversity order keeps the more relevant one and prefers a
  different passage over its near-duplicate

#### Scenario: No vectors are stored

- **WHEN** the index holds no vector for a candidate
- **THEN** its fused rank sets its relevance, it is not penalized for
  similarity, and the caps still apply
