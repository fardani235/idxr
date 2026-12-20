# Spec Delta

## MODIFIED Requirements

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
