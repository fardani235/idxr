# Spec Delta

## MODIFIED Requirements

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
