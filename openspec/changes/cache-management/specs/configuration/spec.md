# Spec Delta

## ADDED Requirements

### Requirement: The cache command reads no settings

`idxr cache` SHALL run without reading the configuration file. It SHALL use the
cache directory and no workspace. The other non-interactive commands keep the
effective-settings rule.

#### Scenario: The cache with no configuration

- **WHEN** `cache list` runs with no configuration file
- **THEN** it reports the cache entries and exits 0

#### Scenario: The cache writes no settings

- **WHEN** a cache command runs
- **THEN** no configuration file is read or written
