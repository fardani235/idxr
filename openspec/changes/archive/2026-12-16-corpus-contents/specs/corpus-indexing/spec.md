# Spec Delta

## ADDED Requirements

### Requirement: A quoted filter value escapes a quote

Inside a quoted filter value, a backslash before a double quote or a backslash
SHALL write that character itself, so a path or heading that holds a quote can
be filtered. No other escape SHALL be recognised. A value that ends inside an
escape SHALL be refused.

#### Scenario: A quote in a path

- **WHEN** a question carries `file:"a\"b.md"`
- **THEN** the filter value is `a"b.md` and that file is searched

#### Scenario: A backslash in a path

- **WHEN** a question carries `file:"a\\b.md"`
- **THEN** the filter value is `a\b.md` and that file is searched

#### Scenario: An incomplete escape

- **WHEN** a quoted value ends with a backslash
- **THEN** the question is refused and the message names the filter

## MODIFIED Requirements

### Requirement: A question can be filtered

Seven filters SHALL be recognised outside quoted phrases: `folder:` a path
prefix, `file:` an exact relative path, `kind:` `markdown`, `md`, or `pdf`,
`heading:` part of the heading path, `section:` a whole heading path, and
`after:`/`before:` a `YYYY-MM-DD` modification date. Values may be quoted.
Repeated folder, file, kind, heading, or section values are alternatives; the
latest `after` and earliest `before` are the bounds; fields combine. It SHALL be
removed before retrieval and generation.

#### Scenario: A folder narrows the question

- **WHEN** a question carries `folder:projects/alpha`
- **THEN** only passages whose path is that folder or below it are searched

#### Scenario: A file narrows the question

- **WHEN** a question carries `file:projects/alpha/plan.md`
- **THEN** only passages of that file are searched

#### Scenario: A file path is exact

- **WHEN** the file filter is `projects/alpha/plan` without the extension
- **THEN** no file matches and no passage is returned

#### Scenario: A file path keeps its case

- **WHEN** the file filter is `Notes/Plan.md` and the stored path is
  `notes/plan.md`
- **THEN** it is another path and no passage is returned

#### Scenario: A short kind is the same as the long one

- **WHEN** the question carries `kind:md`
- **THEN** Markdown passages are searched, and the document reports
  `markdown`

#### Scenario: Repeated dates are bounds

- **WHEN** the question carries two `after` values out of order, or two
  `before` values
- **THEN** the later `after` and the earlier `before` are the bounds

#### Scenario: A quoted value may hold a space

- **WHEN** the question carries `folder:"My Notes"` or `file:"My Notes/plan.md"`
- **THEN** that value is used and the quotes are not part of it

#### Scenario: A filter inside a phrase is text

- **WHEN** `"folder:notes"` is quoted as a phrase
- **THEN** it is searched as a phrase, not applied as a filter

#### Scenario: Repeated values are alternatives

- **WHEN** the question carries `kind:md kind:pdf`
- **THEN** passages of either kind are searched

#### Scenario: Repeated folders and headings are alternatives

- **WHEN** the question carries two `folder` values or two `heading` values
- **THEN** a passage matching either value is searched

#### Scenario: Repeated file values are alternatives

- **WHEN** the question carries two `file` values
- **THEN** passages of either file are searched

#### Scenario: Repeated section values are alternatives

- **WHEN** the question carries two `section` values
- **THEN** passages of either section are searched

#### Scenario: A section narrows to one section

- **WHEN** a file holds `Pricing`, `Pricing / Decision`, `Pricing / Decision
  notes`, and `Pricing / Decision / Budget`, and the question carries
  `file:notes/plan.md section:"Pricing / Decision"`
- **THEN** only passages whose heading path is exactly `Pricing / Decision` are
  searched

#### Scenario: The empty section

- **WHEN** the question carries `section:""`
- **THEN** only passages before a file's first heading are searched

#### Scenario: A file and a heading combine

- **WHEN** the question carries `file:notes/plan.md heading:"Pricing"`
- **THEN** only that file's passages under a heading path holding `Pricing` are
  searched

#### Scenario: An inverted date range is refused

- **WHEN** the latest `after` is later than the earliest `before`
- **THEN** the question is refused, and the message names the range

#### Scenario: A date range uses the modification time

- **WHEN** the question carries `after:2026-01-01 before:2026-02-01`
- **THEN** only passages whose file changed in that range are searched

#### Scenario: An invalid filter is refused

- **WHEN** a date is not `YYYY-MM-DD` or a kind is not one of the three
- **THEN** the question is refused before any search, and the message names
  the filter

#### Scenario: Filters alone are not a question

- **WHEN** the question holds filters and no other word
- **THEN** it is refused, and the message asks for a question
