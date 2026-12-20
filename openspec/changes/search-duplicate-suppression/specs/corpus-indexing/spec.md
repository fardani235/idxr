# Spec Delta

## ADDED Requirements

### Requirement: Duplicate files do not fill results

After hybrid fusion and before the candidate list, section and file caps,
diversity order, or optional re-ranking, search SHALL group indexed files
with identical or near-identical normalized content, choose one representative
file per group, and set aside candidates from the other files. A file SHALL
join a group only when its content is near-identical to that group's
representative. Grouping SHALL work without stored vectors and SHALL not group
files that share only short or incidental text.

#### Scenario: Same document in several formats

- **WHEN** an index holds the same document as a DOCX, an EPUB, and a Markdown
  file and all match a question
- **THEN** passages from only one of the files are sources, and passages from
  the other two are in the dropped set

#### Scenario: Representative is highest ranked

- **WHEN** a duplicate group has matching candidates
- **THEN** the file with the highest-ranked candidate is the representative,
  with deterministic tie-breaking when ranks are equal

#### Scenario: Shared boilerplate does not group

- **WHEN** two different files share only a short heading or common boilerplate
- **THEN** the files are not grouped and both remain candidates

#### Scenario: Identical short files are not grouped

- **WHEN** two short files have identical content
- **THEN** neither file is grouped and both remain candidates

#### Scenario: A similarity chain does not group unrelated files

- **WHEN** file A is near-identical to file B, file B is near-identical to file
  C, and file A is not near-identical to file C
- **THEN** file C is not grouped with file A

#### Scenario: Grouping without vectors

- **WHEN** the index has no stored vectors and holds duplicate files
- **THEN** search still returns sources from one representative file and drops
  the other copies

#### Scenario: Filter can select a copy

- **WHEN** a question filters to one path of a duplicate group
- **THEN** only that file's candidates are considered and its matching passages
  are returned

#### Scenario: Re-ranking sees one copy

- **WHEN** re-ranking is enabled and a duplicate group matches the question
- **THEN** candidates from only the representative file are offered for
  re-ranking

#### Scenario: Suppressed copies keep rank order

- **WHEN** candidates from non-representative files are set aside
- **THEN** they appear in the dropped set in rank order
