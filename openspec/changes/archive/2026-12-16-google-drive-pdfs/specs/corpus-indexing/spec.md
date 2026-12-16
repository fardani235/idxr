# Spec Delta

## MODIFIED Requirements

### Requirement: Index location

The tool SHALL store its index in a cache directory outside the indexed folder,
keyed by the absolute path of that folder. The tool SHALL NOT create, modify, or
delete any file or directory inside the indexed folder, except for its managed
source folders and the hidden files they own inside them.

#### Scenario: The indexed folder is untouched

- **WHEN** indexing completes on a folder
- **THEN** the entries outside a managed source folder, and their modification
  times, are the same as before the run

#### Scenario: A source writes a page

- **WHEN** a source command writes a page
- **THEN** the only new entries are its managed folder and the hidden files it
  owns

#### Scenario: Two managed folders

- **WHEN** `web sync` and `google sync --no-pdfs` write their files
- **THEN** the indexed folder gains `Web`, `Google Docs`, and the hidden files
  of each, and nothing else

#### Scenario: Three managed folders

- **WHEN** `web sync`, `google sync --no-pdfs`, and `db sync` write their files
- **THEN** the indexed folder gains `Web`, `Google Docs`, `Database`, and the
  hidden files of each, and nothing else

#### Scenario: A PDF source writes its files

- **WHEN** the PDF pass writes its files
- **THEN** the indexed folder gains `Drive PDFs` and its hidden files, and
  nothing else
