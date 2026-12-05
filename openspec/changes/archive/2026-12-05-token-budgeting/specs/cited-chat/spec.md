# Spec Delta

## MODIFIED Requirements

### Requirement: Retrieval precedes generation

For each question the tool SHALL retrieve a bounded set of chunks and SHALL
build the prompt from the highest-ranked chunks, adding them in rank order
until its token budget is full. The chunk that does not fit and every
lower-ranked chunk SHALL be left out. Every citation marker in the answer
SHALL refer to one of the chunks included in that prompt. A chunk dropped
from the prompt SHALL not be numbered, cited, or shown as a source.

#### Scenario: Citations come from the retrieved set

- **WHEN** an answer contains the marker `[3]`
- **THEN** citation 3 refers to a chunk that was included in the prompt for that
  answer

#### Scenario: The lowest sources are dropped

- **WHEN** the retrieved chunks do not all fit the token budget
- **THEN** the chunk that does not fit and every lower-ranked chunk are
  dropped, and the answer cites only the chunks that stayed in the prompt

## ADDED Requirements

### Requirement: The chat reports a window too small for any passage

When no passage fits the chat model's window, the chat SHALL say that the
window is too small for the prompt, and SHALL not ask the model.

#### Scenario: The window holds no passage

- **WHEN** a question's best retrieved passage does not fit beside the system
  rules, the question, and the answer reserve
- **THEN** the chat says the window is too small, and no model call is made

### Requirement: The answer shows its prompt cost

An answer SHALL show the estimated prompt tokens against the model's context
window, the answer reserve, and the passages used and dropped. The line SHALL
not displace the answer text or the citation rail.

#### Scenario: A prompt cost line

- **WHEN** an answer is completed
- **THEN** it shows the estimated prompt tokens, the window, the reserve, and
  the used and dropped passages, and the counts are named as estimates when
  they are
