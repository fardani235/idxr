# Spec Delta

## MODIFIED Requirements

### Requirement: Retrieval precedes generation

For each question the tool SHALL retrieve a bounded set of chunks and SHALL
build the prompt from the highest-ranked chunks that fit its token budget.
Every citation marker in the answer SHALL refer to one of the chunks included
in that prompt. A chunk dropped from the prompt SHALL not be numbered, cited,
or shown as a source.

#### Scenario: Citations come from the retrieved set

- **WHEN** an answer contains the marker `[3]`
- **THEN** citation 3 refers to a chunk that was included in the prompt for that
  answer

#### Scenario: The lowest sources are dropped

- **WHEN** the retrieved chunks do not all fit the token budget
- **THEN** the lowest-ranked are dropped, and the answer cites only the chunks
  that stayed in the prompt

## ADDED Requirements

### Requirement: The answer shows its prompt cost

An answer SHALL show the estimated prompt tokens against the model's context
window, the answer reserve, and the passages used and dropped. The line SHALL
not displace the answer text or the citation rail.

#### Scenario: A prompt cost line

- **WHEN** an answer is completed
- **THEN** it shows the estimated prompt tokens, the window, the reserve, and
  the used and dropped passages, and the counts are named as estimates when
  they are
