# Spec Delta

## ADDED Requirements

### Requirement: The embedding check names the relevance floor

The embedding check in `idxr doctor` SHALL name, in its detail, the
meaning-based relevance floor in use, the embedding model it belongs to, and
whether it came from the setting, the model table, or the default. An unknown
model SHALL be reported as using the default. The report's fields SHALL not
change.

#### Scenario: The floor and its source

- **WHEN** `idxr doctor` examines an indexed folder whose model has a
  calibrated floor
- **THEN** the embedding check names the floor and the model

#### Scenario: The setting overrides it

- **WHEN** `search.min_cosine` is above zero
- **THEN** the check names that value and says it came from the setting

#### Scenario: An unknown model

- **WHEN** the index records a model this build does not know
- **THEN** the check names the default and says the model is not known
