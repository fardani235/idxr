# Spec Delta

## MODIFIED Requirements

### Requirement: Incremental update

On a later run the tool SHALL skip a file whose size and modification time are
unchanged since the last index, SHALL re-index a file whose either value
changed, and SHALL remove the chunks of a file that no longer exists. A PDF
whose OCR state is `done` or `incomplete` SHALL also be re-read when the
configured OCR language differs from the language recorded in the index and
the OCR tools are available.

#### Scenario: Unchanged file is not re-read

- **WHEN** the tool runs twice with no file changes between runs
- **THEN** the second run re-embeds no unchanged file and the chunk count is
  identical

#### Scenario: Deleted file leaves no citations

- **WHEN** a file is deleted and the folder is re-indexed
- **THEN** no citation can point at that path afterwards

#### Scenario: An OCR language change re-reads a PDF

- **WHEN** the configured OCR language changes and a PDF whose OCR state is
  `done` or `incomplete` is unchanged, with OCR tools available
- **THEN** that PDF is re-read and re-OCRed while unchanged text-layer-only
  PDFs and other files are skipped
