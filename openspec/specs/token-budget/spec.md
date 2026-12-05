# token-budget Specification

## Purpose

Defines how a prompt is counted, fitted to the chat model's context window, and
trimmed, and what the tool reports about the cost.

## Requirements

### Requirement: The token count is estimated per model

The tool SHALL count the tokens of a prompt through one layer. The layer SHALL
use an exact counter for a model with a local tokenizer, and a conservative
estimate for a model without one, so the estimate is not lower than the model's
own count on the test texts. A count that is an estimate SHALL be named as one
where it is shown.

#### Scenario: A model without a local tokenizer

- **WHEN** a question runs on a model with no local tokenizer
- **THEN** the prompt is counted with the estimate, and the shown count is
  named as an estimate

#### Scenario: The estimate is conservative

- **WHEN** the estimate is compared with the model's own count on the test
  texts
- **THEN** it is not lower

### Requirement: The model context window is known

The tool SHALL use `chat.context_tokens` when it is a positive number.
Otherwise it SHALL learn the chat model's context window from the local
service, then from a table of known remote models, and otherwise use a fixed
fallback. The doctor SHALL report the window and its source.

#### Scenario: The setting overrides the rest

- **WHEN** `chat.context_tokens` is a positive number
- **THEN** that number is the window, for a local model and for a remote one

#### Scenario: The local service reports the window

- **WHEN** the chat model runs on the local service and the service reports
  its context length
- **THEN** the window is that value

#### Scenario: A known remote model

- **WHEN** the chat model is a known remote model
- **THEN** the window is the value for that model

#### Scenario: Nothing is known

- **WHEN** the model is not local and not in the table, and the setting is 0
- **THEN** the window is the fixed fallback, and the doctor says it is a
  fallback

### Requirement: The prompt fits the context

The tool SHALL reserve part of the context for the answer, count the system
rules and the question first, and then admit the previous exchanges and the
highest-ranked passages. It SHALL drop the passage that does not fit and
every lower-ranked passage, and the oldest exchange when the history does not
fit, until the prompt fits. It SHALL call the model only when at least one
passage fits.

#### Scenario: The lowest passages are dropped

- **WHEN** the passages do not all fit
- **THEN** the passage that does not fit and every lower-ranked passage are
  dropped, the highest-ranked stay, and the prompt fits

#### Scenario: The oldest exchange is dropped

- **WHEN** the history and the fixed parts do not fit
- **THEN** the oldest exchange is dropped before any passage is

#### Scenario: No passage fits

- **WHEN** the system rules, the question, and the reserve leave no room for
  the highest-ranked passage
- **THEN** the model is not called, and the outcome names the context as too
  small

### Requirement: The prompt set is what the answer cites

A citation in the answer SHALL refer to a passage in the prompt. A passage
dropped from the prompt SHALL not be numbered, not be cited, and not be shown
as a source. The result SHALL carry the passages used and the passages dropped.

#### Scenario: A dropped passage is not a source

- **WHEN** a passage was dropped from the prompt
- **THEN** it has no number in the answer, and the source list holds only the
  passages that were in the prompt

### Requirement: The answer reserve is requested

The request SHALL set the response limit to the reserved answer size:
`num_predict` for the local service and `max_tokens` for the API endpoint. The
local `num_ctx` SHALL be the model's context window.

#### Scenario: The local request

- **WHEN** the chat model is local
- **THEN** the request carries `num_ctx` equal to the window and `num_predict`
  equal to the reserve

#### Scenario: The remote request

- **WHEN** the chat model is remote
- **THEN** the request carries `max_tokens` equal to the reserve

### Requirement: The prompt cost is reported

The tool SHALL compute the estimated prompt tokens, the context window, the
answer reserve, and the number of passages used and dropped, and SHALL make
them available to the chat and to the `ask` command.

#### Scenario: A question reports its cost

- **WHEN** a question is answered
- **THEN** the outcome carries the prompt tokens, the window, the reserve, and
  the used and dropped passages
