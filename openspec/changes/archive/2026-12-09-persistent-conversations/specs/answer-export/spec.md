# Spec Delta

## MODIFIED Requirements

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
