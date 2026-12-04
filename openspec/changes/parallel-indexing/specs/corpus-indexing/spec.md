# Spec Delta

## MODIFIED Requirements

### Requirement: Interruptible indexing with progress

Indexing SHALL report progress as a count of files completed and a total, in
the folder's file order, and SHALL remain interruptible. An indexing run SHALL
produce the same index as a run that reads the files one at a time. An
interrupted run SHALL leave the previous index usable.

#### Scenario: Interrupted run keeps the old index

- **WHEN** the user cancels indexing after some files are processed
- **THEN** the tool exits its progress view and the previous index still answers
  queries

#### Scenario: Progress follows the folder order

- **WHEN** the files finish reading out of order
- **THEN** the completed count rises in the folder's file order, and it does
  not pass a file that is not written yet

#### Scenario: The index matches a sequential run

- **WHEN** the same folder is indexed with several readers and with one
- **THEN** both indexes hold the same files and the same chunk text in the same
  order, and the summary reports the same counts

## ADDED Requirements

### Requirement: Indexing memory is bounded

Indexing SHALL bound the memory held by files that are read but not yet
written by a fixed budget, whatever the number and size of the files, and
SHALL bound the number of concurrent PDF extractions.

#### Scenario: Many large PDFs stay within the bounds

- **WHEN** a folder holds more large PDFs than the reader count
- **THEN** the number of files in flight and the number of `pdftotext` runs stay
  within the fixed bounds, and the run completes

#### Scenario: One file larger than the budget

- **WHEN** one file is larger than the byte budget
- **THEN** it is read alone, not refused, and the run completes
