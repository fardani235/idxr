# Spec Delta

## MODIFIED Requirements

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

### Requirement: Source view

The source view SHALL show the cited file, opened at the enclosing section of
the cited passage, with the cited range visible and marked, and SHALL scroll
without leaving the view. For a PDF it SHALL show the page the passage belongs
to, state the page number, and mark the passage's lines on that page.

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

## ADDED Requirements

### Requirement: The retrieved order can be re-ranked

When `search.rerank` is `on` and a chat model is configured, the tool SHALL
re-order the retrieved passages with one bounded call before the prompt. On a
timeout, a failure, or an unreadable answer it SHALL keep the fused order. The
call SHALL be bounded by the candidate count and a timeout.

#### Scenario: The call re-orders

- **WHEN** re-ranking is on and the call succeeds
- **THEN** the prompt uses the new order

#### Scenario: The call falls back

- **WHEN** the call times out, fails, or returns unreadable output
- **THEN** the fused order is used, and the document carries the reason code
