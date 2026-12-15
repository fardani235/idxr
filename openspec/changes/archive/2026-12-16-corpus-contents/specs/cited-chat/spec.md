# Spec Delta

## ADDED Requirements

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

## MODIFIED Requirements

### Requirement: The mouse wheel scrolls the page

The mouse wheel SHALL scroll the transcript by a few lines and SHALL NOT
recall a question; the wheel is not an arrow key. With the source view open it
SHALL scroll the source text, and with the contents screen open it SHALL scroll
the tree. A wheel turn SHALL NOT change the question field.

#### Scenario: The wheel over the question field

- **WHEN** the user turns the wheel down while the question field is focused
- **THEN** the transcript moves down and the field keeps its text

#### Scenario: The wheel over the source view

- **WHEN** the source view is open and the user turns the wheel
- **THEN** the source text scrolls, not the question field

#### Scenario: The wheel over the contents screen

- **WHEN** the contents screen is open and the user turns the wheel
- **THEN** the tree scrolls, not the question field
