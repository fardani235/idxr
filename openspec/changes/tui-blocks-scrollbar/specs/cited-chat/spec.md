# Spec Delta

## ADDED Requirements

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
