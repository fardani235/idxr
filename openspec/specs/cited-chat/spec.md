# cited-chat Specification

## Purpose

Lets a user ask questions about the indexed folder in a terminal chat and check
every claim against the passage it came from, without leaving the terminal.

## Requirements
### Requirement: First-run setup

When no configuration exists, the tool SHALL present a setup screen before
indexing anything. The screen SHALL ask for the folder, the chat backend, and
the search mode, and SHALL show for each backend whether it is available and
what it provides. The folder SHALL be enterable by typing and SHALL be
selectable with a browser that lists directories and starts at the folder
already chosen.

#### Scenario: First run asks before indexing

- **WHEN** the tool starts with no configuration file
- **THEN** it shows the setup screen and starts no indexing until the user
  confirms

#### Scenario: Availability is stated, not implied

- **WHEN** the local model service answers on its default port
- **THEN** the setup screen marks the local chat backend as available and names
  the model that would answer

#### Scenario: The folder is chosen from a browser

- **WHEN** the user opens the folder browser, enters a directory, and chooses it
- **THEN** the folder field holds that directory, and the setup screen resumes
  with its checks on the chosen folder

#### Scenario: Cancelling the browser keeps the typed folder

- **WHEN** the user opens the folder browser and closes it without choosing
- **THEN** the folder field keeps the value it had, and the setup screen stays
  open

#### Scenario: A path the field cannot hold

- **WHEN** the user chooses a directory whose name has characters the folder
  field cannot store
- **THEN** the panel stays open, the field keeps its value, and the reason is
  shown

#### Scenario: A hidden directory is listed

- **WHEN** the folder shown by the browser contains a directory whose name
  starts with a dot
- **THEN** the browser lists it

#### Scenario: The browser does not bypass the folder rules

- **WHEN** the chosen directory holds idxr's own cache or configuration
- **THEN** the setup screen reports the folder problem, and indexing does not
  start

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

For each question the tool SHALL retrieve a bounded set of chunks and build
the prompt from the passages in rank order, until the token budget is full. A
passage SHALL be offered as its enclosing section, once per prompt, when the
section is complete within 2000 runes, and as the passage otherwise. A chunk
that does not fit, and every lower-ranked one, SHALL be left out. Every
citation marker SHALL refer to a passage in the prompt, and a dropped passage
SHALL not be numbered, cited, or shown.

#### Scenario: Citations come from the retrieved set

- **WHEN** an answer contains the marker `[3]`
- **THEN** citation 3 refers to a passage that was included in the prompt for
  that answer

#### Scenario: The lowest sources are dropped

- **WHEN** the retrieved passages do not all fit the token budget
- **THEN** the passage that does not fit and every lower-ranked one are
  dropped, and the answer cites only the passages that stayed in the prompt

#### Scenario: A complete section is offered

- **WHEN** the passage's section is complete within the cap
- **THEN** the prompt offers the section's text and locator, and the citation
  still names the passage

#### Scenario: An over-cap section falls back

- **WHEN** the passage's section is longer than the cap
- **THEN** the prompt offers the passage

#### Scenario: A section is offered once

- **WHEN** two passages of one complete section are sources of one prompt
- **THEN** the higher-ranked one is offered as the section and the other as
  its own passage, and both keep their own numbers and citations

### Requirement: The chat reports a window too small for any passage

When no passage fits the chat model's window, the chat SHALL say that the
window is too small for the prompt, and SHALL not ask the model.

#### Scenario: The window holds no passage

- **WHEN** a question's best retrieved passage does not fit beside the system
  rules, the question, and the answer reserve
- **THEN** the chat says the window is too small, and no model call is made

### Requirement: The answer shows its prompt cost

An answer SHALL show the estimated prompt tokens against the model's context
window, the answer reserve, and the passages used and dropped. The line SHALL
not displace the answer text or the citation rail.

#### Scenario: A prompt cost line

- **WHEN** an answer is completed
- **THEN** it shows the estimated prompt tokens, the window, the reserve, and
  the used and dropped passages, and the counts are named as estimates when
  they are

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
number, the source path, and its locator: line range or page for existing
kinds, heading path with character range for HTML, paragraph with character
range for DOCX, and chapter with character range for EPUB. The selected answer
SHALL show the full rail. Other answers SHALL show a collapsed one-line count.

#### Scenario: Older answers stay compact

- **WHEN** the transcript holds three answers and the first is selected
- **THEN** the third answer shows a collapsed count instead of a full rail

#### Scenario: Rail fits a narrow terminal

- **WHEN** the terminal is 80 columns wide
- **THEN** paths in the rail are shortened in the middle and the number and
  locator remain visible for every entry

#### Scenario: A new-format citation names its locator

- **WHEN** an answer cites an HTML heading, a DOCX paragraph, or an EPUB chapter
- **THEN** the rail shows the heading path, paragraph, or chapter and its
  character range beside the path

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

The source view SHALL show the cited file, opened at the enclosing section of
the cited passage, with the cited range visible and marked, and SHALL scroll
without leaving the view. For a PDF it SHALL show the page the passage belongs
to, state the page number, and mark the passage's lines on that page. For
HTML, DOCX, and EPUB it SHALL re-extract canonical text, mark the cited range,
and show the kind-aware locator without repeating the heading already named by
the locator.

#### Scenario: Markdown opens at the cited lines

- **WHEN** the user opens a citation for lines 14 to 38
- **THEN** the file opens with the enclosing section visible, and lines 14 to
  38 are visible and marked

#### Scenario: A section is shown around the passage

- **WHEN** the cited passage sits in a longer section
- **THEN** the view opens at the section, names the section heading, and
  scrolls to the passage with the cited lines marked

#### Scenario: A PDF opens its page

- **WHEN** the user opens a citation to a PDF passage
- **THEN** the view shows the page's extracted text, states the page number,
  and marks the passage's lines

#### Scenario: An HTML, DOCX, or EPUB citation opens

- **WHEN** the user opens a citation to a passage in one of those formats
- **THEN** the view shows the format's canonical text at the cited range and
  names its heading, paragraph, or chapter locator once

### Requirement: Stale citation is disclosed

If the cited file changed on disk after the index was built, the source view
SHALL say that the file changed and SHALL offer to show the current text or to
re-index, instead of silently showing shifted lines.

#### Scenario: File edited after indexing

- **WHEN** a cited note was modified after indexing and the user opens it
- **THEN** the view states that the file changed since indexing

### Requirement: Follow-up questions use recent turns

The prompt for a question SHALL include the previous two exchanges. The
retrieval query SHALL include the current question and the previous two
questions, once each, so a follow-up that omits its subject still finds the
chunks that answer it and a chain of follow-ups keeps its subject. The filters
SHALL come from the current question only. When re-ranking is on and a chat
model can order the candidates, a follow-up whose answer is in the file of the
previous turns SHALL cite it.

#### Scenario: Pronoun follow-up

- **WHEN** the user asks about pricing and then asks "and why?"
- **THEN** the retrieved chunks concern the pricing note, not the whole corpus

#### Scenario: A second follow-up

- **WHEN** the user asks "what is ikagai?", then "who is the chairman?", then
  "and the secretary?"
- **THEN** the third retrieval still concerns the IKAGAI page

#### Scenario: The chairman in a table

- **WHEN** the first question asks what an organisation is, the second asks who
  its chairman is, the name is a row of a table in the same file, and
  re-ranking is on
- **THEN** the second answer names the chairman and cites that passage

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

### Requirement: The setup screen names the search tokenizer

The setup screen SHALL name the keyword tokenizer the configuration selects,
and the command that changes it. Saving the other choices SHALL leave the
tokenizer unchanged.

#### Scenario: The tokenizer is named during setup

- **WHEN** the setup screen shows the search choices
- **THEN** it names the tokenizer in use and `idxr config set --tokenizer` as
  the command that changes it

#### Scenario: Saving keeps the tokenizer

- **WHEN** the user changes the folder or the backends and saves
- **THEN** the tokenizer written to the configuration is the one it had

### Requirement: The indexing screen shows the embedding estimate

While indexing, the screen SHALL show the embedding estimate before the first
embedding request: the passages and tokens, and the time and cost when they
are known. It SHALL show the same numbers as the result line.

#### Scenario: A model change is estimated on screen

- **WHEN** indexing starts with a changed embedding model
- **THEN** the screen names the passages and tokens to embed before the first
  "embedded" line

#### Scenario: What is unknown is said

- **WHEN** no rate or price is known
- **THEN** the screen says the time is unknown and shows no cost

#### Scenario: The estimate stays while the run embeds

- **WHEN** the first embedding batch starts
- **THEN** the estimate is still on the screen, and later progress does not
  erase it

### Requirement: The retrieved order can be re-ranked

When `search.rerank` is `on` and a chat model is configured, the tool SHALL
re-order the candidate passages with one bounded call before the per-file and
per-section caps. The caps SHALL apply to the re-ranked order, and the sources
SHALL be the first passages that pass them, in that order. On a timeout, a
failure, or an unreadable answer the search's capped order SHALL be used
instead. The call SHALL be bounded by the candidate count and a timeout.

#### Scenario: The call re-orders

- **WHEN** re-ranking is on and the call succeeds
- **THEN** the prompt uses the new order

#### Scenario: A capped passage moves in

- **WHEN** the fused order puts a passage of one file past the cap and the call
  ranks it above one that was kept
- **THEN** it is a source and the other is dropped

#### Scenario: A window too small for every candidate

- **WHEN** the candidates do not all fit the model's window
- **THEN** the call uses the passages that fit, and the rest keep the fused
  order

#### Scenario: The search's deeper sources fill the room

- **WHEN** the caps leave room after the re-ranked candidates
- **THEN** the search's own sources beyond them follow and fill it

#### Scenario: The call falls back

- **WHEN** the call times out, fails, or returns unreadable output
- **THEN** the search's capped order is used, and the document carries the reason
  code

### Requirement: The interface shows active filters

While a question carries filters, the terminal interface SHALL show them near
the input or the status line. The transcript SHALL keep the question as the
user typed it.

#### Scenario: The filters are visible

- **WHEN** the user asks a question with `folder:` and `kind:`
- **THEN** the interface shows both filters while the answer is produced

#### Scenario: No filters are shown

- **WHEN** the question carries no filter
- **THEN** no filter line is shown

#### Scenario: A refused question clears the line

- **WHEN** a question is refused for an invalid filter or for filters alone
- **THEN** the previous filter line is cleared and the error is shown

### Requirement: The source view opens the editor

From the source view, a key SHALL open Markdown or text at its cited line, or
HTML, DOCX, or EPUB at the top, in `$EDITOR` or `$VISUAL`, suspend the
interface, and resume after the editor exits. A PDF citation SHALL say a page
cannot be opened in a line editor. An editor that is unset or fails, or a file
that is gone, SHALL leave the view open and say why. The editor SHALL not open
while an answer is written, and the cited file SHALL be read again after it
exits.

#### Scenario: A Markdown citation opens at its line

- **WHEN** the user presses the edit key on a Markdown citation
- **THEN** the editor opens the file at the cited line, and the interface
  resumes when it exits

#### Scenario: A PDF citation

- **WHEN** the user presses the edit key on a PDF citation
- **THEN** the view says a page cannot be opened in a line editor

#### Scenario: A non-line document citation

- **WHEN** the user presses the edit key on an HTML, DOCX, or EPUB citation
- **THEN** the editor opens the file at the top without a line argument

#### Scenario: No editor is set

- **WHEN** both `$EDITOR` and `$VISUAL` are empty
- **THEN** the view stays open and says which variable to set

#### Scenario: An answer is being written

- **WHEN** the edit key is pressed while an answer is still arriving
- **THEN** no editor opens

#### Scenario: The editor exits

- **WHEN** the editor exits without an error
- **THEN** the cited file is read again and the view shows the current text

### Requirement: A citation can be copied

From the transcript or the source view, a key SHALL copy the selected citation
in the export form. It SHALL try the clipboard helpers it finds. When none
works, it SHALL write a 0600 file under the state directory, whose path is
outside the indexed folder, and show its path. It SHALL NOT report a copy that
did not happen. A citation taken from a stored conversation SHALL copy the
reference line only, because the passage is not stored.

#### Scenario: A clipboard helper is available

- **WHEN** a supported clipboard command is on the path
- **THEN** the citation is copied and the interface says so

#### Scenario: No clipboard helper is available

- **WHEN** no supported clipboard command works
- **THEN** the citation is written to a file and the interface shows the path

#### Scenario: No citation is selected

- **WHEN** the copy key is pressed with no citation selected
- **THEN** nothing is copied and no success is reported

#### Scenario: A stored citation

- **WHEN** a citation of a resumed conversation is copied
- **THEN** the text is the reference line, with no passage quote

### Requirement: An answer can be exported

From the transcript, a key SHALL write the selected answered exchange in the
export form to a new file under the state directory and show its path. It SHALL
NOT export a question with no answer, a partial answer, or an exchange that is
not prose.

#### Scenario: An answered question

- **WHEN** the user presses the export key on an answered exchange
- **THEN** a new file holds the question, the answer, and its sources, and the
  interface shows the path

#### Scenario: No answer

- **WHEN** the selected exchange holds passages, a refusal, or no text
- **THEN** nothing is written and the interface says there is no answer

### Requirement: The question field wraps and grows

The question field SHALL wrap the typed text at the panel width and SHALL grow
with the text up to a bound, after which it SHALL keep its height and scroll
inside itself. `Enter` SHALL send the question, and `Alt+Enter` and `Ctrl+J`
SHALL insert a line break. The transcript SHALL shrink by the rows the field
takes, and a passage at the top of the window SHALL stay at the top.

#### Scenario: A long question is readable as it is typed

- **WHEN** text longer than one row is typed
- **THEN** it is shown on several rows, no row is wider than the terminal,
  and the cursor is at the end of the text

#### Scenario: The field stops growing at its bound

- **WHEN** text is typed past the bound
- **THEN** the field keeps its height and scrolls inside itself, and the
  transcript keeps its height

#### Scenario: Enter sends

- **WHEN** `Enter` is pressed and no answer is being written
- **THEN** the question is asked and the field is empty

#### Scenario: A line break

- **WHEN** `Alt+Enter` is pressed and more text is typed
- **THEN** the field starts a second line, and `Enter` sends the whole
  question with the break

#### Scenario: The transcript keeps its place

- **WHEN** the field grows while a passage is at the top of the window
- **THEN** that passage is still at the top of the window

### Requirement: Questions can be recalled

While the question field is focused, `Up` and `Down` SHALL walk the questions
this run asked, newest first, and SHALL keep the text being typed, so walking
back and forward restores it. The recall list SHALL NOT be written to any file;
a question kept in a stored conversation is written there, as the sessions
capability says. The paging keys SHALL keep moving the transcript, and the
arrow keys SHALL keep their meaning when the transcript is focused.

#### Scenario: The last question

- **WHEN** `Up` is pressed once after an answer
- **THEN** the field holds the question just asked

#### Scenario: The draft is kept

- **WHEN** `Up` is pressed while text is being typed and `Down` follows
- **THEN** the typed text is back in the field

#### Scenario: A repeated question is one entry

- **WHEN** the same question is asked twice in a row
- **THEN** the recall holds one entry for it

#### Scenario: Nothing carries over

- **WHEN** the tool is started again
- **THEN** the recall holds no question from the run before

#### Scenario: Paging still moves the transcript

- **WHEN** `PageDown` is pressed while the field is focused
- **THEN** the transcript moves a page, in a few steps with motion `full` and at
  once otherwise, and the field is unchanged

### Requirement: The panel says what is happening

While an answer is being written, the line under the input SHALL say so and
SHALL name the key that stops it.

#### Scenario: The waiting line

- **WHEN** an answer is being written
- **THEN** the line under the input says the answer is being written and names
  the key that stops it

### Requirement: The panel rows are aligned

The filter line, the input rows, the hints, and the status line SHALL start at
the same column, and no row SHALL be wider than the terminal. One rule SHALL
separate the transcript from the input.

#### Scenario: Alignment

- **WHEN** the chat is drawn
- **THEN** the rows below the transcript start at the same column and no row
  is wider than the terminal

### Requirement: The waiting line moves

While an answer is being written and motion is on, the waiting line SHALL show
a moving text indicator at the start of its sentence. With motion `full` or
`subtle` it SHALL move; with `off` it SHALL be still. The line SHALL stay one
row, and the indicator SHALL remain visible when the terminal is narrow.

#### Scenario: Moving

- **WHEN** an answer is being written and motion is not `off`
- **THEN** the waiting line shows a text indicator at its start that changes on
  each frame

#### Scenario: Still

- **WHEN** motion is `off`
- **THEN** the waiting line is the same on every frame

#### Scenario: Narrow

- **WHEN** the terminal is 40 columns wide
- **THEN** the waiting line is one row, no wider than the terminal, and the
  indicator is still visible

### Requirement: The newest answer is marked

When an answer is added, motion is `full`, and the question's marker is in the
window, the marker SHALL be drawn in the accent colour and SHALL return to its
normal colour over a few frames, without changing the number of lines the
exchange takes. With motion `subtle` or `off`, on a terminal that reports no
colour, or with the marker above the window, it SHALL be drawn normal at once.

#### Scenario: The marker fades

- **WHEN** an answer arrives with motion `full` and its marker in the window
- **THEN** its first frame draws the marker in the accent colour and a later
  frame draws it in the normal colour

#### Scenario: The marker is above the window

- **WHEN** a tall answer follows the bottom and its marker is above the window
- **THEN** no fade is drawn and no frame is scheduled

#### Scenario: The line count does not change

- **WHEN** the marker fades
- **THEN** the exchange takes the same number of lines in every frame

#### Scenario: Subtle, off, and no colour skip the fade

- **WHEN** motion is `subtle` or `off`, or the terminal reports no colour
- **THEN** the marker is normal on its first frame

### Requirement: A page jump moves

A page jump SHALL move the transcript in a few steps when motion is `full`, and
SHALL move it directly when motion is `subtle` or `off`. The final position
SHALL be the same in every case.

#### Scenario: A stepped jump

- **WHEN** a page is requested with motion `full`
- **THEN** the window passes through an intermediate position before the final
  one

#### Scenario: The same end

- **WHEN** the same page is requested with motion `off`
- **THEN** the final position equals the animated one

### Requirement: Motion runs only while something moves

The screen SHALL NOT repaint while nothing moves. A running animation SHALL
stop when it finishes, when the answer ends or is stopped, when a new question
starts, and when the screen changes. Every frame SHALL stay within the panel
width and height.

#### Scenario: Idle

- **WHEN** the screen is still
- **THEN** no repaint is scheduled

#### Scenario: The answer ends

- **WHEN** the answer completes or is stopped
- **THEN** the animation stops and the screen stops repainting

#### Scenario: Another screen

- **WHEN** the source view, the setup screen, or the indexing screen opens
- **THEN** the animation stops and its next frame cannot draw there

#### Scenario: Within the panel

- **WHEN** a frame is drawn
- **THEN** it is no wider and no taller than the panel

### Requirement: Motion without colour

On a terminal that reports no colour, the text indicator SHALL still move and
the marker SHALL NOT be coloured.

#### Scenario: No colour

- **WHEN** the terminal reports no colour
- **THEN** the waiting indicator still moves and the newest marker is normal at
  once

### Requirement: The relevance floor follows the embedding model

The tool SHALL choose the meaning-based relevance floor for the embedding model
that produced the stored vectors. A known model SHALL use its calibrated floor;
an unknown model SHALL use a default. `search.min_cosine` SHALL override the
choice when it is above zero.

#### Scenario: A known model uses its floor

- **WHEN** the stored vectors come from a model with a calibrated floor
- **THEN** a passage is returned only when its cosine reaches that floor

#### Scenario: An unknown model uses the default

- **WHEN** the model is unknown and a passage's cosine is 0.45
- **THEN** the default floor of 0.40 returns it, and the 0.50 floor of a known
  model would not

#### Scenario: The setting overrides the floor

- **WHEN** `search.min_cosine` is above zero
- **THEN** that value is the floor, whatever the model

#### Scenario: A paraphrase with no shared word

- **WHEN** a question shares no word with the passage that answers it and its
  cosine reaches the floor
- **THEN** the passage is retrieved and can be a source

#### Scenario: A passage below the floor

- **WHEN** no keyword matches and the best cosine is below the floor
- **THEN** no passage is a source, and the reply says that nothing relevant was
  found

### Requirement: Earlier answers are carried without citation markers

The prompt SHALL carry the previous answers without their citation markers. A
marker is a number into the source list of the turn that produced the answer,
not into the current source list, and the current prompt numbers its sources
again from 1. The stored answer and the transcript SHALL keep their markers,
which are correct for the source list shown with that answer.

#### Scenario: The numbers change between turns

- **WHEN** the previous answer cited sources 1 and 2 and the current question
  retrieves different passages numbered 1 and 2
- **THEN** the prompt carries the earlier answer without `[1]` or `[2]`, so the
  model does not treat the old numbers as the current sources

#### Scenario: The transcript keeps the markers

- **WHEN** the user scrolls back to an earlier answer
- **THEN** its citation markers are still shown, because they refer to the
  sources listed with that answer

### Requirement: The mouse wheel scrolls the page

The mouse wheel SHALL scroll the transcript by a few lines and SHALL NOT
recall a question; the wheel is not an arrow key. With the source view open it
SHALL scroll the source text, with the contents screen open it SHALL scroll
the tree, and with the related screen open it SHALL scroll the related list.
A wheel turn SHALL NOT change the question field.

#### Scenario: The wheel over the question field

- **WHEN** the user turns the wheel down while the question field is focused
- **THEN** the transcript moves down and the field keeps its text

#### Scenario: The wheel over the source view

- **WHEN** the source view is open and the user turns the wheel
- **THEN** the source text scrolls, not the question field

#### Scenario: The wheel over the contents screen

- **WHEN** the contents screen is open and the user turns the wheel
- **THEN** the tree scrolls, not the question field

#### Scenario: The wheel over the related screen

- **WHEN** the related screen is open and the user turns the wheel
- **THEN** the related list scrolls, not the question field

### Requirement: Tool events are kept out of the transcript

The indexing summary, a settings note, and a backend note SHALL be kept in an
event panel, not added to the transcript. The panel SHALL be hidden by default
and toggled with `ctrl+x`. While it is hidden, the hint row SHALL show the
number of unread events. The panel SHALL show the newest events that fit and
say how many earlier lines it does not show. A session disclosure, such as
that the conversation is kept or was not saved, SHALL stay in the transcript.

#### Scenario: Repeated indexing

- **WHEN** the user re-indexes several times
- **THEN** the transcript holds no indexing summary, and the panel holds them

#### Scenario: The panel is hidden

- **WHEN** an index run finishes while the panel is hidden
- **THEN** the hint row shows the unread count, and `ctrl+x` opens the panel

#### Scenario: A session disclosure

- **WHEN** a conversation is first saved
- **THEN** the disclosure is in the transcript, not the event panel

### Requirement: The question field and the submitted question are blocks

The question field SHALL be drawn as a full-width block in one background
colour, and the submitted question as a full-width block in a different
background colour. The two colours SHALL differ so the field and the question
are told apart. The answer SHALL be drawn without either block.

#### Scenario: The field and the question differ

- **WHEN** the field holds a question and a submitted question is on screen
- **THEN** their background colours differ, and the answer has neither

#### Scenario: The block fits the terminal

- **WHEN** the terminal is resized
- **THEN** both blocks span the width, and no row is wider than the terminal

### Requirement: The transcript and the source view show a scrollbar

The transcript SHALL show a scrollbar column on its right when its text is
longer than the window, and the source view SHALL show one for its body. The
thumb SHALL move with the scroll position, and the column SHALL be blank when
the text fits. The source view's thumb follows its line offsets.

#### Scenario: A long transcript

- **WHEN** the transcript is longer than the window
- **THEN** a thumb shows its position on the right

#### Scenario: A short transcript

- **WHEN** the transcript fits
- **THEN** the column is blank

#### Scenario: The source view

- **WHEN** the source file is longer than the body
- **THEN** the thumb follows the offset

### Requirement: The scrollbar takes the mouse

A click on the scrollbar track SHALL move a page toward the click, a drag of
the thumb SHALL scroll with the pointer, and a click elsewhere SHALL do
nothing. The wheel SHALL keep scrolling the page.

#### Scenario: A track click

- **WHEN** the user clicks the track above or below the thumb
- **THEN** the transcript or the source moves a page toward the click

#### Scenario: A thumb drag

- **WHEN** the user presses the thumb and moves the pointer
- **THEN** the page scrolls with the pointer, and releasing ends the drag

#### Scenario: A click elsewhere

- **WHEN** the user clicks outside the scrollbar column
- **THEN** nothing scrolls

### Requirement: The contents screen opens from the chat

The chat SHALL open the contents screen with `ctrl+o`. The screen SHALL close
with `esc` or `ctrl+o`, returning to the question field with its text and the
transcript unchanged. The key SHALL not stop an answer that is being written.

#### Scenario: Open and close

- **WHEN** the user presses `ctrl+o` in the chat and then `esc`
- **THEN** the contents screen opens and then closes to the question field

#### Scenario: The key closes

- **WHEN** the contents screen is open and the user presses `ctrl+o`
- **THEN** the screen closes

#### Scenario: The field is kept

- **WHEN** the user opens and closes the screen while the field holds text
- **THEN** the text is still in the field

#### Scenario: An answer is not stopped

- **WHEN** the user opens the contents screen while an answer is being written
- **THEN** the answer continues and is in the transcript when the screen closes
