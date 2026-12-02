# Spec Delta

## ADDED Requirements

### Requirement: A confirmation that cannot be recorded stops the run

When the setup screen accepts a configuration that sends data off the machine,
the tool SHALL record that confirmation next to the index before any data is
sent. If the record cannot be written, the tool SHALL refuse the configuration
and show the setup screen again instead of continuing.

#### Scenario: The record cannot be written

- **WHEN** the confirmation cannot be recorded next to the index
- **THEN** nothing is sent, the setup screen opens, and the message says
  nothing has been sent
