# Spec Delta

## ADDED Requirements

### Requirement: The ask document carries the filters

With `--json`, an `ask` document SHALL carry `filters` with the active
`folder`, `kind`, `heading`, `after`, and `before` values, each an empty list
or string when not set; `after` and `before` are `YYYY-MM-DD` strings.
`question` SHALL keep the text the user typed.

#### Scenario: The document names the filters

- **WHEN** `ask --json` answers a question with a filter
- **THEN** the document's `filters` object holds the values that were applied

#### Scenario: No filters

- **WHEN** the question carries no filter
- **THEN** every `filters` value is an empty list or string

### Requirement: A filter is reported or refused before the model

The text form SHALL write one line naming the active filters whenever a filter
was applied, including a question that found nothing or had no model, and
`--quiet` SHALL NOT hide it. With `--json` the same line SHALL be written to
standard error. An invalid filter, or filters alone, SHALL be refused with
exit status 2 before any search or model call, with the filter named.

#### Scenario: The text form says what was applied

- **WHEN** `ask` answers a filtered question in text form
- **THEN** one line on standard error names the active filters

#### Scenario: An invalid filter stops the question

- **WHEN** the question carries an invalid filter
- **THEN** the run exits 2 before any search or model call, and the message
  names the filter

#### Scenario: Filters alone are refused

- **WHEN** the question holds filters and no other word
- **THEN** the run exits 2, and the message asks for a question
