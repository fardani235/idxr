# Spec Delta

## MODIFIED Requirements

### Requirement: First-run setup

When no configuration exists, the tool SHALL present a setup screen before
indexing anything. The screen SHALL ask for the folder, the chat backend, and
the search mode, and SHALL show for each backend whether it is available and
what it provides. The folder SHALL be enterable by typing and SHALL be
selectable with a browser that lists directories and starts at the folder
already chosen.

#### Scenario: First run asks before indexing

- **WHEN** the tool starts with no configuration file
- **THEN** it shows the setup screen and starts no indexing until the user
  confirms

#### Scenario: Availability is stated, not implied

- **WHEN** the local model service answers on its default port
- **THEN** the setup screen marks the local chat backend as available and names
  the model that would answer

#### Scenario: The folder is chosen from a browser

- **WHEN** the user opens the folder browser, enters a directory, and chooses it
- **THEN** the folder field holds that directory, and the setup screen resumes
  with its checks on the chosen folder

#### Scenario: Cancelling the browser keeps the typed folder

- **WHEN** the user opens the folder browser and closes it without choosing
- **THEN** the folder field keeps the value it had, and the setup screen stays
  open

#### Scenario: A path the field cannot hold

- **WHEN** the user chooses a directory whose name has characters the folder
  field cannot store
- **THEN** the panel stays open, the field keeps its value, and the reason is
  shown

#### Scenario: A hidden directory is listed

- **WHEN** the folder shown by the browser contains a directory whose name
  starts with a dot
- **THEN** the browser lists it

#### Scenario: The browser does not bypass the folder rules

- **WHEN** the chosen directory holds idxr's own cache or configuration
- **THEN** the setup screen reports the folder problem, and indexing does not
  start
