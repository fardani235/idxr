# corpus-indexing Specification

## Purpose

Turns a local folder of Markdown notes and PDF files into a searchable index of
citable passages, kept current as files change, without modifying the folder.

## Requirements

### Requirement: Source discovery

The tool SHALL index one folder chosen by the user. It SHALL include files
whose extension is `.md`, `.markdown`, or `.pdf`. It SHALL skip hidden
entries, directories named `.git`, and files with any other extension. Skipping
an unsupported file SHALL NOT be reported as an error.

#### Scenario: Only supported files are indexed

- **WHEN** the folder contains `a.md`, `b.pdf`, `c.zip`, and `.hidden.md`
- **THEN** `a.md` and `b.pdf` are indexed and `c.zip` and `.hidden.md` are not

#### Scenario: Unsupported files do not fail the run

- **WHEN** the folder contains more files with unsupported extensions than
  supported ones
- **THEN** indexing completes with a success status and no failure entries

### Requirement: Markdown extraction

For a Markdown file the tool SHALL extract the text while keeping the heading
hierarchy and the content of fenced code blocks. Fenced code blocks SHALL be
stored verbatim, with their language label when present, so an answer can
reproduce and highlight them.

#### Scenario: Code block content is preserved exactly

- **WHEN** a note contains a fenced block labelled `go` with three lines
- **THEN** the stored chunk contains those three lines unchanged and records the
  language label `go`

#### Scenario: Heading path is recorded

- **WHEN** a note has `# Pricing` and a subsection `## Floor`
- **THEN** chunks from that subsection record the heading path `Pricing / Floor`

### Requirement: PDF extraction

For a PDF file the tool SHALL extract text page by page using the `pdftotext`
program, and SHALL record the page number of every chunk it produces.

#### Scenario: Page number is preserved

- **WHEN** a PDF has a paragraph on page 12 that matches a query
- **THEN** the returned chunk reports page 12

#### Scenario: Poppler is missing

- **WHEN** `pdftotext` is not available on the system
- **THEN** every PDF file is reported as unreadable, the message names
  `pdftotext`, and Markdown files are still indexed

### Requirement: Pages without a text layer are reported

A page or file that yields fewer than a small configured minimum of text
characters SHALL be marked as having no usable text. The tool SHALL report
those files in the indexing summary with the reason, and SHALL NOT create
chunks from them.

#### Scenario: Scanned PDF is reported, not cited

- **WHEN** a PDF contains only page images and no text layer
- **THEN** indexing reports the file as having no text layer and no chunk from it
  can be returned as a citation

### Requirement: Chunking follows document structure

The tool SHALL split Markdown text at heading boundaries and SHALL split PDF
text at page boundaries. A chunk that exceeds the configured maximum size SHALL
be divided with a configured overlap between adjacent parts. No chunk SHALL
combine text from two different PDF pages or from two top-level Markdown
sections.

#### Scenario: Large section is split with overlap

- **WHEN** one Markdown section is longer than the configured maximum chunk size
- **THEN** it produces several chunks, adjacent chunks share the configured
  overlap, and every chunk stays inside that section

### Requirement: A file that exceeds the chunk limit is refused while it is read

The tool SHALL refuse a file that would produce more than the per-file chunk
limit, and SHALL name that limit in the reported reason. The sections and
chunks the tool builds for one file SHALL be bounded by the limit and not by
the number of headings in the file, so a crafted file cannot exhaust memory
before the refusal.

#### Scenario: Crafted file of minimal headings is refused

- **WHEN** a Markdown file within the size limit holds far more headings than
  the per-file chunk limit
- **THEN** indexing refuses the file as too large, the reason names the limit,
  and the run completes with the other files indexed

### Requirement: Every chunk carries an exact locator

Each chunk SHALL record the absolute file path, the character range, and the
first and last line number for Markdown, or the page number and character range
for PDF. The locator SHALL be sufficient to display the identical chunk text
from the source file.

#### Scenario: Markdown locator round-trips

- **WHEN** a chunk records lines 14 to 38 of a file
- **THEN** reading those lines from the file reproduces the stored chunk text

### Requirement: Index location

The tool SHALL store its index in a cache directory outside the indexed folder,
keyed by the absolute path of that folder. The tool SHALL NOT create, modify, or
delete any file or directory inside the indexed folder.

#### Scenario: The indexed folder is untouched

- **WHEN** indexing completes on a folder
- **THEN** the set of entries in that folder and their modification times are
  the same as before the run

### Requirement: Incremental update

On a later run the tool SHALL skip a file whose size and modification time are
unchanged since the last index, SHALL re-index a file whose either value
changed, and SHALL remove the chunks of a file that no longer exists.

#### Scenario: Unchanged file is not re-read

- **WHEN** the tool runs twice with no file changes between runs
- **THEN** the second run re-embeds no unchanged file and the chunk count is
  identical

#### Scenario: Deleted file leaves no citations

- **WHEN** a file is deleted and the folder is re-indexed
- **THEN** no citation can point at that path afterwards

### Requirement: Keyword index always available

Every chunk SHALL be entered into a full-text index that supports BM25 ranking
over terms and quoted phrases, and keyword search SHALL work with no network
access and no model installed.

#### Scenario: Exact term search offline

- **WHEN** meaning-based search is disabled and the machine has no network
- **THEN** a query for a term present in one note returns that note's chunk first

### Requirement: Optional meaning-based index

When meaning-based search is enabled, the tool SHALL compute one embedding per
chunk with the configured embedding backend and store it with the chunk. The
index SHALL record the identity of the embedding model that produced it.

#### Scenario: Model identity is recorded

- **WHEN** chunks are embedded with model `nomic-embed-text`
- **THEN** the index metadata names that model

#### Scenario: Changed embedding model invalidates vectors

- **WHEN** the configured embedding model differs from the one recorded in the
  index
- **THEN** meaning-based search is unavailable until the chunks are re-embedded,
  and the tool says so

### Requirement: Hybrid result merging

When both search modes are enabled, the tool SHALL merge the keyword ranking and
the meaning-based ranking into one result list, so the list contains both exact
term matches and paraphrased matches.

#### Scenario: Both kinds of match appear

- **WHEN** a question has an exact term in one note and a paraphrase in another,
  and both modes are enabled
- **THEN** the merged result list contains chunks from both notes

### Requirement: Embedding failures degrade to keyword search

If the embedding backend is unreachable or returns an error, the tool SHALL
continue with keyword search for that run and SHALL report the failure once,
with the backend address.

#### Scenario: Ollama stops during indexing

- **WHEN** the embedding backend becomes unreachable part way through indexing
- **THEN** indexing completes using keyword search only and the summary reports
  the backend address that failed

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

### Requirement: Index schema upgrades

An index of an older supported schema SHALL be carried forward by versioned
steps when the steps can keep the stored chunks and vectors. Each step SHALL
run in a transaction, and a failed step SHALL leave the index at its previous
version and usable. An index written by a newer build SHALL be refused, not
deleted.

#### Scenario: An older index is upgraded in place

- **WHEN** an index of an older schema with chunks and vectors is opened
- **THEN** the steps run, the recorded version becomes the current one, and the
  file, chunk, and vector counts are unchanged

#### Scenario: A step fails

- **WHEN** a migration step returns an error
- **THEN** the index keeps its previous version and rows, and the run reports
  the failure without rebuilding

#### Scenario: The index is newer than the build

- **WHEN** the index records a schema version newer than this build knows
- **THEN** the tool refuses it and names the version, and does not delete it

### Requirement: A destructive upgrade is disclosed

When an upgrade needs the index discarded, the tool SHALL name the reason in
the result and SHALL report how many passages were embedded again, with the
embedding backend and, for a remote backend, its address. The doctor SHALL say
whether the next run upgrades or rebuilds.

#### Scenario: A rebuild names its cost

- **WHEN** a destructive upgrade discards the index and the run embeds again
- **THEN** the result names the reason and the number of passages embedded,
  with the backend and its address when it is remote

#### Scenario: The doctor names what comes next

- **WHEN** `doctor` examines an index of an older schema
- **THEN** it says that the next run upgrades the index, or that it rebuilds
  it when the step is destructive

### Requirement: Index maintenance

After a full rebuild or a large change, the tool SHALL analyse the database,
optimise the full-text index, and compact the database when pages were freed.
The result SHALL report the index size and the vector size.

#### Scenario: A rebuild is maintained

- **WHEN** the chunk settings changed and the index was rebuilt
- **THEN** the analysis and the full-text optimisation ran, the database was
  compacted, and the result reports the index and vector sizes

#### Scenario: A small change is not maintained

- **WHEN** a run changes one note in a folder of a thousand unchanged notes
- **THEN** the maintenance does not run, and the result reports no sizes for it

#### Scenario: Removed files free pages

- **WHEN** a run removes files and the database has free pages
- **THEN** the database is compacted and the reported index size is the size
  after compaction

### Requirement: Indexing memory is bounded

Indexing SHALL bound the memory held by files that are read but not yet
written by a fixed budget, whatever the number and size of the files, and
SHALL bound the number of concurrent PDF extractions. The budget SHALL cover
what a file holds while it is read and chunked, not only its result: apart
from a PDF extraction in progress, which the extraction bound covers, no
memory a file holds SHALL grow with its size or its text beyond what the file
is charged.

#### Scenario: Many large PDFs stay within the bounds

- **WHEN** a folder holds more large PDFs than the reader count
- **THEN** the number of files in flight and the number of `pdftotext` runs stay
  within the fixed bounds, and the run completes

#### Scenario: One file larger than the budget

- **WHEN** one file is larger than the byte budget
- **THEN** it is read alone, not refused, and the run completes

#### Scenario: Headings that would repeat into every passage

- **WHEN** a Markdown file within the size and chunk limits holds many small
  sections under long headings, so that their heading paths would hold more
  than the per-file heading limit
- **THEN** indexing refuses the file as too large while it is read, the reason
  names the limit, and no chunk is built for it

#### Scenario: One large section or one large page

- **WHEN** a Markdown file at the size limit is a single section, or a PDF
  yields a single page of text near the output limit
- **THEN** what the file holds while it is chunked stays within what it is
  charged, and its chunks are the same as before

#### Scenario: More code blocks or pages than the limits

- **WHEN** a Markdown file holds more fenced code blocks than the per-file
  limit, or a PDF yields more pages than the per-document limit
- **THEN** indexing refuses the file as too large, the reason names the limit,
  and the run completes with the other files indexed
