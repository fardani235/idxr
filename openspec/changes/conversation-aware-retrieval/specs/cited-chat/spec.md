# Spec Delta

## ADDED Requirements

### Requirement: The relevance floor follows the embedding model

The tool SHALL choose the meaning-based relevance floor for the embedding model
that produced the stored vectors. A known model SHALL use its calibrated floor;
an unknown model SHALL use a default. `search.min_cosine` SHALL override the
choice when it is above zero.

#### Scenario: A known model uses its floor

- **WHEN** the stored vectors come from a model with a calibrated floor
- **THEN** a passage is returned only when its cosine reaches that floor

#### Scenario: An unknown model uses the default

- **WHEN** the model is unknown and a passage's cosine is 0.45
- **THEN** the default floor of 0.40 returns it, and the 0.50 floor of a known
  model would not

#### Scenario: The setting overrides the floor

- **WHEN** `search.min_cosine` is above zero
- **THEN** that value is the floor, whatever the model

#### Scenario: A paraphrase with no shared word

- **WHEN** a question shares no word with the passage that answers it and its
  cosine reaches the floor
- **THEN** the passage is retrieved and can be a source

#### Scenario: A passage below the floor

- **WHEN** no keyword matches and the best cosine is below the floor
- **THEN** no passage is a source, and the reply says that nothing relevant was
  found

### Requirement: A question is embedded for retrieval

When the embedding model documents a retrieval instruction, the tool SHALL
embed each question with that instruction and SHALL embed documents without
it. A model that documents none SHALL receive the question and the document as
they are.

#### Scenario: A model with an instruction

- **WHEN** the model is a qwen3 embedding model
- **THEN** a question's request carries the instruction and an index run's
  request does not

#### Scenario: A model without one

- **WHEN** the model documents no retrieval instruction
- **THEN** the question and the document use the same form

## MODIFIED Requirements

### Requirement: Follow-up questions use recent turns

The prompt for a question SHALL include the previous two exchanges. The
retrieval query SHALL include the current question and the previous two
questions, once each, so a follow-up that omits its subject still finds the
chunks that answer it and a chain of follow-ups keeps its subject. The filters
SHALL come from the current question only. When re-ranking is on and a chat
model can order the candidates, a follow-up whose answer is in the file of the
previous turns SHALL cite it.

#### Scenario: Pronoun follow-up

- **WHEN** the user asks about pricing and then asks "and why?"
- **THEN** the retrieved chunks concern the pricing note, not the whole corpus

#### Scenario: A second follow-up

- **WHEN** the user asks "what is ikagai?", then "who is the chairman?", then
  "and the secretary?"
- **THEN** the third retrieval still concerns the IKAGAI page

#### Scenario: The chairman in a table

- **WHEN** the first question asks what an organisation is, the second asks who
  its chairman is, the name is a row of a table in the same file, and
  re-ranking is on
- **THEN** the second answer names the chairman and cites that passage

### Requirement: The retrieved order can be re-ranked

When `search.rerank` is `on` and a chat model is configured, the tool SHALL
re-order the candidate passages with one bounded call before the per-file and
per-section caps. The caps SHALL apply to the re-ranked order, and the sources
SHALL be the first passages that pass them, in that order. On a timeout, a
failure, or an unreadable answer the fused order SHALL be capped instead. The
call SHALL be bounded by the candidate count and a timeout.

#### Scenario: The call re-orders

- **WHEN** re-ranking is on and the call succeeds
- **THEN** the prompt uses the new order

#### Scenario: A capped passage moves in

- **WHEN** the fused order puts a passage of one file past the cap and the call
  ranks it above one that was kept
- **THEN** it is a source and the other is dropped

#### Scenario: A window too small for every candidate

- **WHEN** the candidates do not all fit the model's window
- **THEN** the call uses the passages that fit, and the rest keep the fused
  order

#### Scenario: The call falls back

- **WHEN** the call times out, fails, or returns unreadable output
- **THEN** the fused order is capped, and the document carries the reason code
