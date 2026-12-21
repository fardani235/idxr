# corpus-indexing Specification

## Purpose

Turns a local folder of Markdown notes and PDF files into a searchable index of
citable passages, kept current as files change, without modifying the folder.

## Requirements
### Requirement: Source discovery

The tool SHALL index one folder chosen by the user. It SHALL include files
whose extension is `.md`, `.markdown`, `.pdf`, `.txt`, `.html`, `.docx`, or
`.epub`, with source kinds `markdown`, `pdf`, `text`, `html`, `docx`, and
`epub` respectively. It SHALL skip hidden entries, directories named `.git`,
and files with any other extension. Skipping an unsupported file SHALL NOT be
reported as an error.

#### Scenario: Only supported files are indexed

- **WHEN** the folder contains `a.md`, `b.pdf`, `c.txt`, `d.html`, `e.docx`,
  `f.epub`, an unsupported file, and `.hidden.md`
- **THEN** the supported files are indexed with their kinds and the others are
  not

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
program, SHALL use the OCR fallback for a page without enough text when the
OCR tools are available, and SHALL record the page number of every chunk it
produces.

#### Scenario: Page number is preserved

- **WHEN** a PDF has a paragraph on page 12 that matches a query
- **THEN** the returned chunk reports page 12

#### Scenario: Poppler is missing

- **WHEN** `pdftotext` is not available on the system
- **THEN** every PDF file is reported as unreadable, the message names
  `pdftotext`, and Markdown files are still indexed

#### Scenario: An OCR page keeps its page number

- **WHEN** a PDF page without a text layer is recognized by OCR and its text
  matches a query
- **THEN** the returned chunk reports that page number

### Requirement: Pages without a text layer are reported

A page or file that yields fewer than a small configured minimum of text
characters after OCR when the OCR tools are available SHALL be marked as having
no usable text. The tool SHALL report those files in the indexing summary with
the reason, and SHALL NOT create chunks from them.

#### Scenario: Scanned PDF is reported, not cited

- **WHEN** a PDF contains only page images and no text layer, and the OCR tools
  are unavailable or cannot read the page
- **THEN** indexing reports the file as having no text layer and no chunk from
  it can be returned as a citation

#### Scenario: A mixed PDF names the remaining pages

- **WHEN** a PDF has text pages and a page that still has no usable text after
  OCR
- **THEN** indexing reports the pages without text by number and creates no
  chunks from those pages

### Requirement: Chunking follows document structure

The tool SHALL split Markdown and HTML text at heading boundaries, PDF text
at page boundaries, DOCX text at paragraph boundaries, EPUB text at chapter
boundaries, and text files at one document boundary. A chunk that exceeds the
configured maximum size SHALL be divided with a configured overlap between
adjacent parts. No chunk SHALL combine text from two different PDF pages,
EPUB chapters, DOCX paragraphs, HTML headings, or Markdown sections.

#### Scenario: Large section is split with overlap

- **WHEN** one Markdown, HTML, DOCX, or EPUB unit is longer than the configured
  maximum chunk size
- **THEN** it produces several chunks, adjacent chunks share the configured
  overlap, and every chunk stays inside that unit

#### Scenario: A chunk never crosses a document boundary

- **WHEN** adjacent pages, chapters, paragraphs, or heading sections are
  short enough to fit together
- **THEN** each passage still belongs to one boundary unit and names that unit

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

Each chunk SHALL record the absolute file path and a format locator: line
numbers for Markdown, text, and canonical HTML text; page number and character
range for PDF; heading path and character range for HTML; paragraph number and
character range for DOCX; chapter number and character range for EPUB. The
locator SHALL be sufficient to display the identical chunk text from the
source file, or from cached OCR page text for an OCR page.

#### Scenario: Markdown locator round-trips

- **WHEN** a chunk records lines 14 to 38 of a file
- **THEN** reading those lines from the file reproduces the stored chunk text

#### Scenario: Text and HTML locators round-trip

- **WHEN** a chunk comes from text or HTML
- **THEN** re-extracting that format reproduces the stored chunk text at its
  line range or heading path and character range

#### Scenario: Paragraph and chapter locators round-trip

- **WHEN** a chunk comes from DOCX or EPUB
- **THEN** re-extracting that format reproduces the stored chunk text at its
  paragraph number or chapter number and character range

#### Scenario: An OCR page locator round-trips

- **WHEN** a chunk records a page number and character range of OCR text
- **THEN** reading that range of the cached OCR page text reproduces the stored
  chunk text at the recorded page number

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
the folder's file order, and SHALL report OCR page progress as supplemental
progress through the same callback without changing file order. An indexing
run SHALL produce the same index as a run that reads the files one at a time.
An interrupted run SHALL leave the previous index usable.

#### Scenario: Interrupted run keeps the old index

- **WHEN** the user cancels indexing after some files are processed
- **THEN** the tool exits its progress view and the previous index still answers
  queries

#### Scenario: Progress follows the folder order

- **WHEN** the files finish reading out of order
- **THEN** the completed count rises in the folder's file order, and it does
  not pass a file that is not written yet

#### Scenario: OCR progress is supplemental

- **WHEN** OCR pages are processed while files are read in parallel
- **THEN** OCR page progress names the file and candidate page count without
  changing the order of completed file counts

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
SHALL bound the number of concurrent PDF extractions and OCR pipelines. The
budget SHALL cover what a file holds while it is read and chunked, not only
its result: apart from a PDF extraction in progress, which the extraction
bound covers, no memory a file holds SHALL grow with its size or its text
beyond what the file is charged.

#### Scenario: Many large PDFs stay within the bounds

- **WHEN** a folder holds more large PDFs than the reader count
- **THEN** the number of files in flight, the number of `pdftotext` runs, and
  the number of OCR pipelines stay within the fixed bounds, and the run
  completes

#### Scenario: A PDF at the OCR text budget

- **WHEN** a PDF's text-layer and OCR pages together reach the 64 MiB
  page-text budget
- **THEN** the file stays within what it is charged, remaining OCR pages are
  reported unusable, and the run completes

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

### Requirement: An embedding run is estimated before it sends

Before the first embedding request, a run SHALL count the passages without
vectors and SHALL estimate the tokens with the conservative estimator, the time
from a recorded rate when one matches the model and backend, and the cost in US
dollars when the backend is remote and a price is set. It SHALL report the
estimate before the first request.

#### Scenario: A model change counts the whole corpus

- **WHEN** the embedding model changed and the old vectors were discarded
- **THEN** the estimate counts every stored passage

#### Scenario: A resumed run counts what remains

- **WHEN** an earlier run stopped part way and the next run starts
- **THEN** the estimate counts only the passages without vectors

#### Scenario: A local backend has no cost

- **WHEN** the embedding backend is local
- **THEN** the estimate states the passages and tokens, and no cost

#### Scenario: No rate is recorded

- **WHEN** no rate is recorded for the model and backend
- **THEN** the estimate says the time is unknown

#### Scenario: A remote backend without a price

- **WHEN** the backend is remote and the price is not set
- **THEN** the estimate states the passages and tokens, and no cost

#### Scenario: A remote backend with a price

- **WHEN** the backend is remote and a price is set
- **THEN** the estimate states a cost in US dollars, from the tokens and the
  price

### Requirement: The embedding rate is recorded

After a successful embedding run of at least a small number of passages, the
index SHALL record passages per second with the model and the backend. An
estimate SHALL use the rate only when the model and backend match. A run whose
embedding failed or that was interrupted SHALL NOT replace the recorded rate.

#### Scenario: The next estimate uses the rate

- **WHEN** a run embedded at least the small number of passages for a model,
  and a later run uses the same model and backend
- **THEN** the later estimate gives a time from the recorded rate

#### Scenario: Another model has no rate

- **WHEN** the embedding model changed
- **THEN** the estimate says the time is unknown until the new model has run

#### Scenario: A failed run keeps the old rate

- **WHEN** a run fails or is interrupted while embedding
- **THEN** the previously recorded rate is unchanged

### Requirement: Each passage names its section

Every stored passage SHALL name the section it came from. A Markdown section
SHALL be one heading's text, an HTML section one heading's text, a PDF page
one section, a DOCX paragraph one section, an EPUB chapter one section, and a
text file one section. The index SHALL store each section's heading path, line,
paragraph, chapter, or page range, and character range. The text of a section
SHALL be reconstructable from its passages.

#### Scenario: An earlier index is upgraded in place

- **WHEN** an index of schema version 3 is opened by a run that may write
- **THEN** its files, passages, and vectors are unchanged, and every passage
  names a section

#### Scenario: A new file is indexed

- **WHEN** a Markdown file with headings, an HTML file with headings, a PDF
  with pages, a DOCX with paragraphs, an EPUB with chapters, or a text file is
  indexed
- **THEN** each passage names its heading, page, paragraph, chapter, or
  document section and records that section's locator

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

### Requirement: A question can be filtered

Seven filters SHALL be recognised outside quoted phrases: `folder:` a path
prefix, `file:` an exact relative path, `kind:` one of `markdown`, `md`, `pdf`,
`text`, `txt`, `html`, `docx`, or `epub`, `heading:` part of the heading path,
`section:` a whole heading path, and `after:`/`before:` a `YYYY-MM-DD` date.
Repeated values are alternatives; latest `after` and earliest `before` are
bounds; fields combine. The filter SHALL be removed before retrieval and
generation.

#### Scenario: A folder narrows the question

- **WHEN** a question carries `folder:projects/alpha`
- **THEN** only passages whose path is that folder or below it are searched

#### Scenario: A file narrows the question

- **WHEN** a question carries `file:projects/alpha/plan.md`
- **THEN** only passages of that file are searched

#### Scenario: A file path is exact

- **WHEN** the file filter is `projects/alpha/plan` without the extension
- **THEN** no file matches and no passage is returned

#### Scenario: A file path keeps its case

- **WHEN** the file filter is `Notes/Plan.md` and the stored path is
  `notes/plan.md`
- **THEN** it is another path and no passage is returned

#### Scenario: A short kind is the same as the long one

- **WHEN** the question carries `kind:md`
- **THEN** Markdown passages are searched, and the document reports
  `markdown`

#### Scenario: Repeated dates are bounds

- **WHEN** the question carries two `after` values out of order, or two
  `before` values
- **THEN** the later `after` and the earlier `before` are the bounds

#### Scenario: A quoted value may hold a space

- **WHEN** the question carries `folder:"My Notes"` or `file:"My Notes/plan.md"`
- **THEN** that value is used and the quotes are not part of it

#### Scenario: A filter inside a phrase is text

- **WHEN** `"folder:notes"` is quoted as a phrase
- **THEN** it is searched as a phrase, not applied as a filter

#### Scenario: Repeated values are alternatives

- **WHEN** the question carries `kind:md kind:pdf`
- **THEN** passages of either kind are searched

#### Scenario: Repeated folders and headings are alternatives

- **WHEN** the question carries two `folder` values or two `heading` values
- **THEN** a passage matching either value is searched

#### Scenario: Repeated file values are alternatives

- **WHEN** the question carries two `file` values
- **THEN** passages of either file are searched

#### Scenario: Repeated section values are alternatives

- **WHEN** the question carries two `section` values
- **THEN** passages of either section are searched

#### Scenario: A section narrows to one section

- **WHEN** a file holds `Pricing`, `Pricing / Decision`, `Pricing / Decision
  notes`, and `Pricing / Decision / Budget`, and the question carries
  `file:notes/plan.md section:"Pricing / Decision"`
- **THEN** only passages whose heading path is exactly `Pricing / Decision` are
  searched

#### Scenario: The empty section

- **WHEN** the question carries `section:""`
- **THEN** only passages before a file's first heading are searched

#### Scenario: A file and a heading combine

- **WHEN** the question carries `file:notes/plan.md heading:"Pricing"`
- **THEN** only that file's passages under a heading path holding `Pricing` are
  searched

#### Scenario: An inverted date range is refused

- **WHEN** the latest `after` is later than the earliest `before`
- **THEN** the question is refused, and the message names the range

#### Scenario: A date range uses the modification time

- **WHEN** the question carries `after:2026-01-01 before:2026-02-01`
- **THEN** only passages whose file changed in that range are searched

#### Scenario: An invalid filter is refused

- **WHEN** a date is not `YYYY-MM-DD` or a kind is not one of the accepted
  kinds
- **THEN** the question is refused before any search, and the message names
  the filter and accepted kinds

#### Scenario: Filters alone are not a question

- **WHEN** the question holds filters and no other word
- **THEN** it is refused, and the message asks for a question

#### Scenario: Text alias maps to text

- **WHEN** the question carries `kind:txt`
- **THEN** text passages are searched and the document reports `text`

#### Scenario: New kinds narrow a question

- **WHEN** the question carries `kind:html`, `kind:docx`, or `kind:epub`
- **THEN** only passages from files of that kind are searched

### Requirement: A filter applies before ranking

Keyword search SHALL add the filter to its query. Meaning-based search SHALL
score only the matching passages with an exact scan when a filter is active,
because the approximate index cannot apply the filter. Fusion, diversity, and
re-ranking SHALL see only the filtered passages.

#### Scenario: Keyword search is filtered

- **WHEN** a filtered question runs with keyword search
- **THEN** only matching passages are ranked, and no others are returned

#### Scenario: Meaning-based search is filtered

- **WHEN** a filtered question runs with meaning-based search
- **THEN** only matching passages are scored, and the return is the best of
  them

#### Scenario: Nothing matches

- **WHEN** the filter matches no passage
- **THEN** the question returns no passage and asks no model to answer

#### Scenario: An unfiltered question is unchanged

- **WHEN** a question carries no filter
- **THEN** both paths run as they did before

### Requirement: A quoted filter value escapes a quote

Inside a quoted filter value, a backslash before a double quote or a backslash
SHALL write that character itself, so a path or heading that holds a quote can
be filtered. No other escape SHALL be recognised. A value that ends inside an
escape SHALL be refused.

#### Scenario: A quote in a path

- **WHEN** a question carries `file:"a\"b.md"`
- **THEN** the filter value is `a"b.md` and that file is searched

#### Scenario: A backslash in a path

- **WHEN** a question carries `file:"a\\b.md"`
- **THEN** the filter value is `a\b.md` and that file is searched

#### Scenario: An incomplete escape

- **WHEN** a quoted value ends with a backslash
- **THEN** the question is refused and the message names the filter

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

### Requirement: Workspace effective settings drive indexing and search

Indexing, search, and embedding for a workspace SHALL use that workspace's
effective tokenizer, search mode, embedding backend and model, embedding
price, relevance floor, and re-ranking. "Configured" in the existing
requirements SHALL mean the effective setting of the selected workspace.
Changing an override SHALL trigger the existing keyword rebuild, re-embedding,
or estimate rules for that workspace's folder only. A folder-only run SHALL
use global settings.

#### Scenario: Workspace tokenizer override rebuilds that folder

- **WHEN** a workspace tokenizer override changes to `unicode`
- **THEN** the next indexing run rebuilds the keyword index for that workspace's
  folder without reading the corpus again, and other workspaces are unchanged

#### Scenario: Workspace embedding override re-embeds that folder

- **WHEN** a workspace embedding model override changes
- **THEN** the next indexing run re-embeds that workspace's folder and leaves
  other workspaces unchanged

#### Scenario: Estimate uses workspace embedding overrides

- **WHEN** an estimate runs for a workspace with embedding model or price
  overrides
- **THEN** it uses that workspace's effective embedding model and price

#### Scenario: Search uses workspace overrides

- **WHEN** search runs for a workspace with search mode, query embedding model,
  or relevance floor overrides
- **THEN** it uses those effective settings and the tokenizer recorded in the
  index, and re-ranking is not used

#### Scenario: Ask uses workspace overrides

- **WHEN** ask runs for a workspace with search mode, embedding model,
  relevance floor, or re-ranking overrides
- **THEN** it uses those effective settings and the tokenizer recorded in the
  index

#### Scenario: Folder-only run uses global settings

- **WHEN** a folder-only run targets a folder that a workspace also names
- **THEN** it uses global settings, and the next workspace run uses the
  workspace overrides and applies the existing rebuild, re-embedding, or
  re-OCR rule if effective settings differ
