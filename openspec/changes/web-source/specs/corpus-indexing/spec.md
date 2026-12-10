# Spec Delta

## MODIFIED Requirements

### Requirement: Index location

The tool SHALL store its index in a cache directory outside the indexed folder,
keyed by the absolute path of that folder. The tool SHALL NOT create, modify, or
delete any file or directory inside the indexed folder, except for its managed
folder and the hidden files it owns inside it.

#### Scenario: The indexed folder is untouched

- **WHEN** indexing completes on a folder
- **THEN** the entries outside a managed source folder, and their modification
  times, are the same as before the run

#### Scenario: A source writes a page

- **WHEN** a source command writes a page
- **THEN** the only new entries are its managed folder and the hidden files it
  owns
