# Spec Delta

## ADDED Requirements

### Requirement: Tool events are kept out of the transcript

The indexing summary, a settings note, and a backend note SHALL be kept in an
event panel, not added to the transcript. The panel SHALL be hidden by default
and toggled with `ctrl+x`. While it is hidden, the hint row SHALL show the
number of unread events. The panel SHALL show the newest events that fit and
say how many earlier lines it does not show. A session disclosure, such as
that the conversation is kept or was not saved, SHALL stay in the transcript.

#### Scenario: Repeated indexing

- **WHEN** the user re-indexes several times
- **THEN** the transcript holds no indexing summary, and the panel holds them

#### Scenario: The panel is hidden

- **WHEN** an index run finishes while the panel is hidden
- **THEN** the hint row shows the unread count, and `ctrl+x` opens the panel

#### Scenario: A session disclosure

- **WHEN** a conversation is first saved
- **THEN** the disclosure is in the transcript, not the event panel
