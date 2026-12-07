# Spec Delta

## ADDED Requirements

### Requirement: A question can be filtered

Five filters SHALL be recognised outside quoted phrases: `folder:` a path
prefix, `kind:` `markdown`, `md`, or `pdf`, `heading:` a part of the heading
path, and `after:`/`before:` a `YYYY-MM-DD` date on the file's modification
time. Values may be quoted. Repeated folder, kind, or heading values are
alternatives; repeated `after` keeps the latest and `before` the earliest;
fields combine. The filter SHALL be removed from the question sent for
retrieval and generation.

#### Scenario: A folder narrows the question

- **WHEN** a question carries `folder:projects/alpha`
- **THEN** only passages whose path is that folder or below it are searched

#### Scenario: A short kind is the same as the long one

- **WHEN** the question carries `kind:md`
- **THEN** Markdown passages are searched, and the document reports
  `markdown`

#### Scenario: Repeated dates are bounds

- **WHEN** the question carries two `after` values out of order, or two
  `before` values
- **THEN** the later `after` and the earlier `before` are the bounds

#### Scenario: A quoted value may hold a space

- **WHEN** the question carries `folder:"My Notes"`
- **THEN** that folder is used and the quotes are not part of the value

#### Scenario: A filter inside a phrase is text

- **WHEN** `"folder:notes"` is quoted as a phrase
- **THEN** it is searched as a phrase, not applied as a filter

#### Scenario: Repeated values are alternatives

- **WHEN** the question carries `kind:md kind:pdf`
- **THEN** passages of either kind are searched

#### Scenario: Repeated folders and headings are alternatives

- **WHEN** the question carries two `folder` values or two `heading` values
- **THEN** a passage matching either value is searched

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

### Requirement: A filter applies before ranking

Keyword search SHALL add the filter to its query. Meaning-based search SHALL
score only the matching passages with an exact scan when a filter is active,
because the approximate index cannot apply the filter. Fusion, diversity, and
re-ranking SHALL see only the filtered passages.

#### Scenario: Keyword search is filtered

- **WHEN** a filtered question runs with keyword search
- **THEN** only matching passages are ranked, and no others are returned

#### Scenario: Meaning-based search is filtered

- **WHEN** a filtered question runs with meaning-based search
- **THEN** only matching passages are scored, and the return is the best of
  them

#### Scenario: Nothing matches

- **WHEN** the filter matches no passage
- **THEN** the question returns no passage and asks no model to answer

#### Scenario: An unfiltered question is unchanged

- **WHEN** a question carries no filter
- **THEN** both paths run as they did before
