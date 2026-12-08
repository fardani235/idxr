# Spec Delta

## ADDED Requirements

### Requirement: A citation has one Markdown form

A citation SHALL be a reference line with the path, locator, and heading,
followed by the passage as a Markdown quote. Control characters SHALL be made
visible or replaced, never passed through; the passage's own newlines SHALL be
kept; and an empty heading SHALL be omitted. The terminal, the clipboard, and a
saved answer SHALL use this one form.

#### Scenario: A cited passage

- **WHEN** a citation with a heading is copied
- **THEN** the text is the reference line and the quoted passage

#### Scenario: A passage without a heading

- **WHEN** the citation has no heading
- **THEN** the reference line holds the path and locator and no empty heading

### Requirement: A saved answer is Markdown

A saved answer SHALL start with the question as a heading, then the answer
text, then a source list whose items carry the citation number and use the
citation form. The answer SHALL keep its paragraphs and code fences, a quoted
passage SHALL be capped at 1000 runes, and the file SHALL be UTF-8 and end with
one newline.

#### Scenario: An answer with sources

- **WHEN** an answered question is exported
- **THEN** the file holds the question, the answer, and every cited source

#### Scenario: The citation numbers have gaps

- **WHEN** the answer cites source 1 and source 3
- **THEN** the list keeps the labels 1 and 3 and does not renumber them

#### Scenario: The model cites nothing

- **WHEN** the answer was shown every retrieved passage because it cited none
- **THEN** the export lists those passages, as the interface does

#### Scenario: A long passage

- **WHEN** a cited passage is longer than 1000 runes
- **THEN** the quote is cut at a rune boundary and marked as cut

### Requirement: An export is written atomically

An export SHALL be written to a temporary file in the destination directory
with mode 0600 and renamed into place. A missing destination directory SHALL
be created with mode 0700. An existing file SHALL be refused unless overriding
is requested.

#### Scenario: A new file

- **WHEN** the destination does not exist
- **THEN** the export is written and renamed into place

#### Scenario: A missing directory

- **WHEN** the destination directory does not exist
- **THEN** it is created and the export is written

#### Scenario: An existing file

- **WHEN** the destination exists and overriding was not requested
- **THEN** nothing is written and the run says the file exists

#### Scenario: Overriding is requested

- **WHEN** the destination exists and overriding was requested
- **THEN** the file is replaced in one rename
