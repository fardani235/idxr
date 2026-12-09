# answer-export Specification

## Purpose

Defines the one Markdown form of a citation and a saved answer, the rules
that keep a note or a model from changing the document around it, and the way
an export is written to a file.

## Requirements

### Requirement: A citation has one Markdown form

A citation SHALL be a reference line with the path, locator, and heading,
followed by the passage as a Markdown quote. Control characters SHALL be made
visible or replaced, never passed through; the passage's own newlines SHALL be
kept; and an empty heading SHALL be omitted. The terminal, the clipboard, and a
saved answer SHALL use this one form. A citation taken from a stored
conversation SHALL be the reference line only and SHALL NOT add an empty quote,
because the passage is not stored.

#### Scenario: A cited passage

- **WHEN** a citation with a heading is copied
- **THEN** the text is the reference line and the quoted passage

#### Scenario: A passage without a heading

- **WHEN** the citation has no heading
- **THEN** the reference line holds the path and locator and no empty heading

#### Scenario: A citation from a stored conversation

- **WHEN** a citation of a resumed conversation is copied or exported
- **THEN** it is the reference line and there is no quote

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

### Requirement: Text that can act beyond its words is made literal

An export SHALL make a tag, a comment, an image, a link reference definition,
and a line that is only a list marker literal text, except inside a code block
or a code span. A bare list marker line SHALL be escaped, so it cannot end the
list item that holds the quote.

#### Scenario: A tag or an image

- **WHEN** a note contains a tag or an image
- **THEN** the export shows the characters as text, and the viewer fetches
  nothing

#### Scenario: A bare list marker

- **WHEN** a passage holds a line that is only `-`, `1.`, or `1)` between
  blank lines
- **THEN** the line is escaped and the source list stays whole

### Requirement: A saved answer is checked before it is written

A saved answer SHALL be read back before it is returned, and SHALL end with the
rule, the sources heading, and the source list whole and last, with each label
plain text and no tag, image, or script the export did not write. When the
answer does not pass as Markdown, it SHALL be written as a quote; when it still
does not pass, as an indented code block; and if even that fails, it SHALL be
left out with a note, so the file is never silently wrong.

#### Scenario: The answer would break the list

- **WHEN** the answer's Markdown would end the list item early
- **THEN** it is written as a quote, and the file passes the readback

#### Scenario: The answer still does not pass

- **WHEN** even the quote does not pass the readback
- **THEN** the answer is written as code, or left out with a note

### Requirement: An export is not written inside the indexed folder

An export SHALL be refused when its destination lies inside the indexed
folder, including a path that reaches it through a symbolic link or through a
directory changed while the write runs. The refusal SHALL be based on the
directory that is opened, not only on the path text.

#### Scenario: A path inside the folder

- **WHEN** the destination is under the indexed folder
- **THEN** nothing is written and the run names the folder

#### Scenario: A link into the folder

- **WHEN** the destination is outside by name but a directory on the way is a
  symbolic link into the folder
- **THEN** nothing is written and the run refuses the destination

### Requirement: A destination that is not a file is refused

A destination that is a directory, a device, a pipe, or a path ending in a
separator SHALL be refused, and nothing SHALL be written.

#### Scenario: A directory

- **WHEN** the destination is a directory
- **THEN** the export is refused

#### Scenario: A pipe or a device

- **WHEN** the destination is a pipe or a device
- **THEN** the export is refused
