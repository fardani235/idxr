# Spec Delta

## ADDED Requirements

### Requirement: The setup screen names the search tokenizer

The setup screen SHALL name the keyword tokenizer the configuration selects,
and the command that changes it. Saving the other choices SHALL leave the
tokenizer unchanged.

#### Scenario: The tokenizer is named during setup

- **WHEN** the setup screen shows the search choices
- **THEN** it names the tokenizer in use and `idxr config set --tokenizer` as
  the command that changes it

#### Scenario: Saving keeps the tokenizer

- **WHEN** the user changes the folder or the backends and saves
- **THEN** the tokenizer written to the configuration is the one it had
