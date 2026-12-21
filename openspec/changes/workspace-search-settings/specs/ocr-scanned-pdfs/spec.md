# Spec Delta

## ADDED Requirements

### Requirement: Workspace OCR language override

A workspace's effective `ocr.language` SHALL be the language used for OCR of
that workspace's PDFs. Changing or removing a workspace OCR override SHALL
make the next indexing run with OCR tools retry unchanged PDFs whose OCR state
is `done` or `incomplete`, while other workspaces keep their language. A
folder-only run SHALL use the global OCR language.

#### Scenario: Workspace OCR language is used

- **WHEN** a workspace sets `ocr.language` to `ind+eng` and indexes a scanned
  PDF
- **THEN** OCR runs with `ind+eng` for that workspace

#### Scenario: Changing a workspace OCR override re-reads that folder

- **WHEN** a workspace OCR language override changes
- **THEN** the next indexing run with OCR tools retries unchanged PDFs whose OCR
  state is `done` or `incomplete` in that workspace's folder

#### Scenario: Removing a workspace OCR override re-reads that folder

- **WHEN** a workspace OCR language override is removed and the global OCR
  language differs from the recorded language
- **THEN** the next indexing run with OCR tools retries unchanged PDFs whose OCR
  state is `done` or `incomplete` in that workspace's folder

#### Scenario: Other workspaces keep their language

- **WHEN** one workspace changes its OCR language override
- **THEN** other workspaces keep their effective OCR language

#### Scenario: Folder-only run uses global OCR language

- **WHEN** a folder-only run indexes a folder that a workspace also names
- **THEN** it uses the global OCR language, and the next workspace run uses the
  workspace override and applies the existing re-OCR rule if the language
  differs
