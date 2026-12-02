# cited-chat Specification

## Purpose

Lets a user ask questions about the indexed folder in a terminal chat and check
every claim against the passage it came from, without leaving the terminal.

## Requirements

### Requirement: First-run setup

When no configuration exists, the tool SHALL present a setup screen before
indexing anything. The screen SHALL ask for the folder, the chat backend, and
the search mode, and SHALL show for each backend whether it is available and
what it provides.

#### Scenario: First run asks before indexing

- **WHEN** the tool starts with no configuration file
- **THEN** it shows the setup screen and starts no indexing until the user
  confirms

#### Scenario: Availability is stated, not implied

- **WHEN** the local model service answers on its default port
- **THEN** the setup screen marks the local chat backend as available and names
  the model that would answer

### Requirement: Unmet requirements are shown as exact commands

When a selected backend needs a model that is not present, the setup screen
SHALL show the exact command that installs it, and SHALL NOT begin indexing
until the user either runs it or chooses a different option.

#### Scenario: Embedding model is missing

- **WHEN** meaning-based search is selected and the local service has no
  embedding model
- **THEN** the screen shows `ollama pull nomic-embed-text` and offers keyword
  search as an alternative

### Requirement: Projects to the operating system keyring

An API key SHALL be read from the operating system keyring when one is
available. A key SHALL NOT be written to the configuration file in plain text.

#### Scenario: Key is not in the configuration file

- **WHEN** a user configures an API key through the setup screen
- **THEN** the configuration file contains no plain-text copy of that key

### Requirement: Settings are reversible

The setup choices SHALL be reachable again at any time. Changing the chat
backend SHALL NOT discard the index. Changing the embedding model or the
chunking settings SHALL mark the index as needing a rebuild and say so.

#### Scenario: Chat backend change keeps the index

- **WHEN** the user switches the chat backend from local to an API key
- **THEN** the existing index is reused and no re-indexing starts

### Requirement: The tool works without any model

When no chat backend is configured or available, the tool SHALL still index the
folder and answer a question with a ranked list of cited passages. It SHALL state
that no chat model is configured and that it is showing search results instead of
written prose.

#### Scenario: No backend installed

- **WHEN** the machine has no local model service and no API key
- **THEN** a question produces ranked, cited passages with a notice that no chat
  model is configured

### Requirement: Retrieval precedes generation

For each question the tool SHALL retrieve a bounded set of chunks and SHALL put
only those chunks into the model prompt. Every citation marker in the answer
SHALL refer to one of the chunks included in that prompt.

#### Scenario: Citations come from the retrieved set

- **WHEN** an answer contains the marker `[3]`
- **THEN** citation 3 refers to a chunk that was included in the prompt for that
  answer

### Requirement: Invented citations are removed

A citation marker that does not match a chunk in the prompt SHALL be removed
from the displayed answer, and the answer SHALL be marked as containing an
unsupported reference.

#### Scenario: Model invents source five

- **WHEN** the prompt held four chunks and the answer contains `[5]`
- **THEN** the marker is removed and the answer carries the unsupported-reference
  marker

### Requirement: Empty retrieval is answered honestly

When no chunk reaches the relevance floor, the tool SHALL say that the folder
contains nothing relevant and SHALL NOT produce an answer with citations.

#### Scenario: Question outside the corpus

- **WHEN** the question shares no terms and no meaning with any chunk
- **THEN** the reply states that nothing relevant was found and shows no
  citations

### Requirement: Answers stream and can be stopped

The answer text SHALL appear progressively as it is generated. A cancel key
SHALL stop generation, keep the text already shown, and leave the prompt usable.

#### Scenario: Cancel keeps partial text

- **WHEN** the user presses the cancel key during generation
- **THEN** generation stops, the partial answer stays in the transcript, and the
  input line accepts a new question

### Requirement: Code in answers is highlighted

A fenced code block in an answer SHALL be displayed with syntax highlighting
for its language, and long lines SHALL be wrapped or scrollable. Code SHALL NOT
be truncated.

#### Scenario: Go snippet is highlighted

- **WHEN** an answer contains a fenced block labelled `go`
- **THEN** the block is rendered with syntax highlighting and no line is lost

### Requirement: Citation rail

Each answer with citations SHALL show a rail that lists, for each citation, a
number, the source path, and the line range or page. The selected answer SHALL
show the full rail. Other answers SHALL show a collapsed one-line count.

#### Scenario: Older answers stay compact

- **WHEN** the transcript holds three answers and the first is selected
- **THEN** the third answer shows a collapsed count instead of a full rail

#### Scenario: Rail fits a narrow terminal

- **WHEN** the terminal is 80 columns wide
- **THEN** paths in the rail are shortened in the middle and the number and
  locator remain visible for every entry

### Requirement: Keyboard navigation without a mouse

From the input, a focus key SHALL move focus to the transcript. With the
transcript focused, movement keys SHALL change the selected citation, a step key
SHALL change the selected answer, and an open key SHALL open the selected
citation. `esc` SHALL return to the previous focus level.

#### Scenario: Open, read, return

- **WHEN** the transcript is focused and the user presses the open key on
  citation 2
- **THEN** the source view opens at that citation and `esc` returns focus to the
  same citation

### Requirement: Source view

The source view SHALL show the cited file with the cited range visible and
marked, and SHALL scroll without leaving the view. For a PDF it SHALL show the
cited page's extracted text and state the page number.

#### Scenario: Markdown opens at the cited lines

- **WHEN** the user opens a citation for lines 14 to 38
- **THEN** the file opens with those lines visible and marked

### Requirement: Stale citation is disclosed

If the cited file changed on disk after the index was built, the source view
SHALL say that the file changed and SHALL offer to show the current text or to
re-index, instead of silently showing shifted lines.

#### Scenario: File edited after indexing

- **WHEN** a cited note was modified after indexing and the user opens it
- **THEN** the view states that the file changed since indexing

### Requirement: Follow-up questions use recent turns

The prompt for a question SHALL include the previous two exchanges. The
retrieval query SHALL include the current question and the previous question, so
a follow-up that omits its subject still finds relevant chunks.

#### Scenario: Pronoun follow-up

- **WHEN** the user asks about pricing and then asks "and why?"
- **THEN** the retrieved chunks concern the pricing note, not the whole corpus

### Requirement: Remote transfer is disclosed

When a chat or embedding backend sends data off the machine, the setup screen
SHALL state what is sent: the question and retrieved passages for chat, and the
whole corpus for a remote embedding backend.

#### Scenario: Remote embeddings warn about the corpus

- **WHEN** a remote embedding backend is selected
- **THEN** the screen states that the text of indexed files leaves the machine

### Requirement: Status line

The chat screen SHALL show the indexed folder, the file and chunk counts, the
active search mode, and the identity of the model that produced the selected
answer.

#### Scenario: Model identity is visible

- **WHEN** an answer was produced by a local model
- **THEN** the status line names that model next to the answer's source

### Requirement: A confirmation that cannot be recorded stops the run

When the setup screen accepts a configuration that sends data off the machine,
the tool SHALL record that confirmation next to the index before any data is
sent. If the record cannot be written, the tool SHALL refuse the configuration
and show the setup screen again instead of continuing.

#### Scenario: The record cannot be written

- **WHEN** the confirmation cannot be recorded next to the index
- **THEN** nothing is sent, the setup screen opens, and the message says
  nothing has been sent
