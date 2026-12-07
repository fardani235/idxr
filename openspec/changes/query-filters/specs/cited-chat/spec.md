# Spec Delta

## ADDED Requirements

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
