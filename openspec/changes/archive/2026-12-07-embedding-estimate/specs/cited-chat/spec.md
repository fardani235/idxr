# Spec Delta

## ADDED Requirements

### Requirement: The indexing screen shows the embedding estimate

While indexing, the screen SHALL show the embedding estimate before the first
embedding request: the passages and tokens, and the time and cost when they
are known. It SHALL show the same numbers as the result line.

#### Scenario: A model change is estimated on screen

- **WHEN** indexing starts with a changed embedding model
- **THEN** the screen names the passages and tokens to embed before the first
  "embedded" line

#### Scenario: What is unknown is said

- **WHEN** no rate or price is known
- **THEN** the screen says the time is unknown and shows no cost

#### Scenario: The estimate stays while the run embeds

- **WHEN** the first embedding batch starts
- **THEN** the estimate is still on the screen, and later progress does not
  erase it
