# Spec Delta

## ADDED Requirements

### Requirement: An embedding run is estimated before it sends

Before the first embedding request, a run SHALL count the passages without
vectors and SHALL estimate the tokens with the conservative estimator, the time
from a recorded rate when one matches the model and backend, and the cost in US
dollars when the backend is remote and a price is set. It SHALL report the
estimate before the first request.

#### Scenario: A model change counts the whole corpus

- **WHEN** the embedding model changed and the old vectors were discarded
- **THEN** the estimate counts every stored passage

#### Scenario: A resumed run counts what remains

- **WHEN** an earlier run stopped part way and the next run starts
- **THEN** the estimate counts only the passages without vectors

#### Scenario: A local backend has no cost

- **WHEN** the embedding backend is local
- **THEN** the estimate states the passages and tokens, and no cost

#### Scenario: No rate is recorded

- **WHEN** no rate is recorded for the model and backend
- **THEN** the estimate says the time is unknown

#### Scenario: A remote backend without a price

- **WHEN** the backend is remote and the price is not set
- **THEN** the estimate states the passages and tokens, and no cost

#### Scenario: A remote backend with a price

- **WHEN** the backend is remote and a price is set
- **THEN** the estimate states a cost in US dollars, from the tokens and the
  price

### Requirement: The embedding rate is recorded

After a successful embedding run of at least a small number of passages, the
index SHALL record passages per second with the model and the backend. An
estimate SHALL use the rate only when the model and backend match. A run whose
embedding failed or that was interrupted SHALL NOT replace the recorded rate.

#### Scenario: The next estimate uses the rate

- **WHEN** a run embedded at least the small number of passages for a model,
  and a later run uses the same model and backend
- **THEN** the later estimate gives a time from the recorded rate

#### Scenario: Another model has no rate

- **WHEN** the embedding model changed
- **THEN** the estimate says the time is unknown until the new model has run

#### Scenario: A failed run keeps the old rate

- **WHEN** a run fails or is interrupted while embedding
- **THEN** the previously recorded rate is unchanged
