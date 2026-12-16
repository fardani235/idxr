# Spec Delta

## Purpose

Keeps keys, tokens, and other secret values out of the passages sent to a
remote chat model, while keeping the original text locally.

## ADDED Requirements

### Requirement: Remote chat prompts are scanned

When the chat backend is a remote endpoint that is not on this machine, the
tool SHALL scan the text and heading of every passage placed in an answer
prompt and a re-ranking prompt and replace each detected secret with
`[redacted]` before prompt fitting and sending. A local chat model and a remote
endpoint on this machine SHALL NOT be scanned.

#### Scenario: An answer prompt

- **WHEN** a remote chat question sends a passage holding an API key
- **THEN** the prompt sent to the model holds `[redacted]` and not the key

#### Scenario: A re-ranking prompt

- **WHEN** remote re-ranking is on and a candidate passage holds a secret
- **THEN** the re-ranking request holds `[redacted]` and not the secret

#### Scenario: A local chat model

- **WHEN** the chat backend is local and a passage holds a key
- **THEN** no scan runs and the model receives the passage as it is

#### Scenario: A loopback remote endpoint

- **WHEN** the chat backend is remote with a loopback address
- **THEN** no scan runs and no redaction notice is shown

### Requirement: Only the outbound prompt changes

Redaction SHALL change only the copies of passages sent to the model. The
index, the passage text shown or cited locally, and the passages stored with a
conversation SHALL keep the original text. Asking the same question again
SHALL redact the same values.

#### Scenario: A local citation keeps the original

- **WHEN** an answer cites a passage whose secret was redacted in the prompt
- **THEN** the local citation still shows the original passage text

#### Scenario: The index is unchanged

- **WHEN** a question redacts a passage
- **THEN** the index and the file on disk are unchanged

### Requirement: Secret detection

The scanner SHALL detect common credential shapes: private-key blocks, JSON
Web Tokens, cloud access keys, known API token prefixes, authorization bearer
or basic values, and high-entropy runs of at least 24 letters, digits, or
URL-safe base64 characters that contain a letter and a digit. Ordinary prose
and short values SHALL NOT be redacted by the high-entropy rule.

#### Scenario: Common key shapes

- **WHEN** a passage holds an AWS access key, a GitHub token, a Google API key,
  a Slack token, a Stripe key, a JSON Web Token, a bearer token, or a private
  key block
- **THEN** each value is replaced with `[redacted]`

#### Scenario: A high-entropy value

- **WHEN** a passage holds a 32-character random hexadecimal or base64 value
- **THEN** the value is replaced with `[redacted]`

#### Scenario: Ordinary text

- **WHEN** a passage holds prose or a short identifier with no secret shape
- **THEN** the passage is sent unchanged

### Requirement: The allowlist keeps safe values

A candidate secret SHALL be kept unchanged when any pattern in
`redaction.allow` matches the whole candidate. Other secret values in the same
passage SHALL still be redacted. The allowlist SHALL be empty unless the
configuration sets it.

#### Scenario: An allowed value

- **WHEN** a candidate is a known-safe example matching an allowlist pattern
- **THEN** it remains in the prompt unchanged and is not counted as redacted

#### Scenario: Another value in the same passage

- **WHEN** an allowlisted value and a real key appear in one passage
- **THEN** only the real key is replaced

#### Scenario: A partial match

- **WHEN** an allowlist pattern matches only part of a candidate
- **THEN** the candidate is still redacted

### Requirement: The model is told

Each redaction SHALL replace the matched value with `[redacted]`. Every model
prompt SHALL tell the model that `[redacted]` replaces text removed before
sending and that the model must not guess or restore it.

#### Scenario: Markers and instruction

- **WHEN** two secret values in a passage are redacted
- **THEN** the prompt holds two `[redacted]` markers and tells the model not to
  guess the removed text

### Requirement: The reader is told

When at least one value is redacted for a question, the terminal chat SHALL
show a visible note and `ask` SHALL write a warning containing the number of
values replaced and the name `redaction.allow`; the same warning SHALL be in
the JSON `warnings` list. The notice SHALL NOT contain a removed value. When
no value is redacted, no notice SHALL appear.

#### Scenario: A chat note

- **WHEN** a remote chat question redacts a value
- **THEN** the exchange shows a note naming the number of values replaced and
  `redaction.allow`

#### Scenario: An ask warning

- **WHEN** `ask --json` redacts two values
- **THEN** stderr and `warnings` carry the same sentence with the count and no
  secret text

#### Scenario: No redaction

- **WHEN** a question sends clean passages or uses a local model
- **THEN** no redaction notice is shown

### Requirement: Redacted text is what is counted

Redaction SHALL happen before answer prompt fitting, token counting, re-ranking
fit and token counting, and egress recording. An egress line and prompt cost
SHALL describe the redacted request actually sent, and a source SHALL still fit
or drop whole using its redacted text.

#### Scenario: The fit uses redacted text

- **WHEN** a source fits only after its secret is replaced
- **THEN** the source is included, and its prompt count uses the redacted text

#### Scenario: The egress count uses redacted text

- **WHEN** a question with a redacted passage is sent to a remote chat model
- **THEN** the egress line and the prompt cost report the redacted request's
  token count

#### Scenario: Re-ranking fit uses redacted text

- **WHEN** a re-ranking candidate fits only after redaction
- **THEN** the re-ranking call is sent with the redacted candidate and its
  redacted token count
