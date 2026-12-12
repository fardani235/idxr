# Spec Delta

## ADDED Requirements

### Requirement: Earlier answers are carried without citation markers

The prompt SHALL carry the previous answers without their citation markers. A
marker is a number into the source list of the turn that produced the answer,
not into the current source list, and the current prompt numbers its sources
again from 1. The stored answer and the transcript SHALL keep their markers,
which are correct for the source list shown with that answer.

#### Scenario: The numbers change between turns

- **WHEN** the previous answer cited sources 1 and 2 and the current question
  retrieves different passages numbered 1 and 2
- **THEN** the prompt carries the earlier answer without `[1]` or `[2]`, so the
  model does not treat the old numbers as the current sources

#### Scenario: The transcript keeps the markers

- **WHEN** the user scrolls back to an earlier answer
- **THEN** its citation markers are still shown, because they refer to the
  sources listed with that answer
