# Spec Delta

## ADDED Requirements

### Requirement: The mouse wheel scrolls the page

The mouse wheel SHALL scroll the transcript by a few lines and SHALL NOT
recall a question; the wheel is not an arrow key. With the source view open it
SHALL scroll the source text. A wheel turn SHALL NOT change the question
field.

#### Scenario: The wheel over the question field

- **WHEN** the user turns the wheel down while the question field is focused
- **THEN** the transcript moves down and the field keeps its text

#### Scenario: The wheel over the source view

- **WHEN** the source view is open and the user turns the wheel
- **THEN** the source text scrolls, not the question field
