# secret-redaction Specification

## Purpose

Keeps keys, tokens, and other secret values out of the passages sent to a
remote chat model, while keeping the original text locally.

## Requirements

### Requirement: Remote chat prompts are scanned

When the chat backend is a remote endpoint that is not on this machine, the
tool SHALL scan the text and heading of every passage placed in an answer
prompt and a re-ranking prompt and replace each detected secret with
`[redacted]` before prompt fitting and sending. A local chat model and a remote
endpoint on this machine SHALL NOT be scanned.

#### Scenario: An answer prompt

- **WHEN** a remote chat question sends a passage holding an API key
- **THEN** the prompt sent to the model holds `[redacted]` and not the key

#### Scenario: A heading

- **WHEN** a passage's heading holds a secret
- **THEN** the prompt heading holds `[redacted]` and not the secret

#### Scenario: A re-ranking prompt

- **WHEN** remote re-ranking is on and a candidate passage holds a secret
- **THEN** the re-ranking request holds `[redacted]` and not the secret

#### Scenario: A secret across the re-ranking boundary

- **WHEN** a re-ranking secret starts before the clipping boundary and ends
  after it
- **THEN** the whole secret is replaced before clipping, no prefix of it is
  sent, and the `[redacted]` marker is not split

#### Scenario: A local chat model

- **WHEN** the chat backend is local and a passage holds a key
- **THEN** no scan runs and the source block keeps the passage as it is

#### Scenario: A loopback remote endpoint

- **WHEN** the chat backend is remote with a loopback address
- **THEN** no scan runs and no redaction notice is shown

### Requirement: Only the outbound prompt changes

Redaction SHALL change only the copies of passages sent to the model. The
index, local citation text, in-memory exchange hits, and stored citation
records SHALL keep the original text. The conversation store keeps citation
places and answer text, not passage text. Asking the same question again SHALL
redact the same values.

#### Scenario: A local citation keeps the original

- **WHEN** an answer cites a passage whose secret was redacted in the prompt
- **THEN** the local citation still shows the original passage text

#### Scenario: A stored conversation

- **WHEN** a question with a redacted prompt is saved to a session
- **THEN** the stored exchange keeps the original citation place and answer,
  and the store holds no passage text

#### Scenario: The index is unchanged

- **WHEN** a question redacts a passage
- **THEN** the index and the file on disk are unchanged

### Requirement: Questions and remote embeddings are not scanned

The scanner SHALL apply only to passage text and headings offered to the remote
chat model. The question, earlier conversation turns, and remote embedding
batches SHALL be sent without redaction by this change.

#### Scenario: A question and an earlier turn

- **WHEN** the question or an earlier turn holds a key and the chat model is
  remote
- **THEN** that text is sent as typed, and only passage replacements are counted

#### Scenario: A remote embedding batch

- **WHEN** indexing sends passages to a remote embedding backend
- **THEN** the embedding batch is sent as the passages are, with no redaction

### Requirement: Secret detection

The scanner SHALL detect common credential shapes: private-key blocks, JSON
Web Tokens, cloud access keys, known API token prefixes, authorization bearer
or basic values, and high-entropy runs of at least 32 bytes of ASCII letters,
digits, or standard or URL-safe base64 punctuation that contain a letter and a
digit and have a character entropy of at least 3.0 bits per byte. Ordinary
prose and short values SHALL NOT be redacted by the high-entropy rule.

#### Scenario: Common key shapes

- **WHEN** a passage holds an AWS access key, a GitHub token, a Google API key,
  a Slack token, a Stripe key, a JSON Web Token, a bearer or basic token, or a
  private key block
- **THEN** each value is replaced with `[redacted]`

#### Scenario: A private key cut by the passage

- **WHEN** a passage holds a private-key block without its END line, or the
  last lines of one without its BEGIN line
- **THEN** the lines of the key that the passage holds are replaced with
  `[redacted]`, including a last line too short for the high-entropy rule

#### Scenario: A high-entropy value

- **WHEN** a passage holds a 32-character random hexadecimal or base64 value
- **THEN** the value is replaced with `[redacted]`

#### Scenario: Ordinary text

- **WHEN** a passage holds prose or a short identifier with no secret shape
- **THEN** the passage is sent unchanged

### Requirement: Padding does not hide a value

A run of at least 32 bytes SHALL also be a high-entropy candidate when any 32
bytes in a row inside it contain a letter and a digit and have a character
entropy of at least 3.0 bits per byte, whatever the entropy of the whole run.

#### Scenario: A value joined to padding

- **WHEN** a 32-character random value is joined to a long run of one
  repeated character, such as `=` or `0`
- **THEN** the run is replaced with `[redacted]`

#### Scenario: Padding alone

- **WHEN** a run holds no 32 bytes in a row that pass the rule
- **THEN** the run is sent unchanged

### Requirement: A value cut by the edge of a passage

The text of a passage can begin or end inside a value, because a file is cut
into passages by length. In the text of a passage, the run of letters, digits,
base64 punctuation, and dots that touches the first or the last byte SHALL be
replaced when it is at least 8 bytes long and holds a letter and a digit. A
heading SHALL NOT be scanned by this rule.

#### Scenario: The start of a token ends a passage

- **WHEN** a passage ends with the first 10 characters of a 40-character token
- **THEN** those characters are replaced with `[redacted]` in the answer prompt
  and in the re-ranking request

#### Scenario: The end of a token starts a passage

- **WHEN** a passage begins with the last 16 characters of a token
- **THEN** those characters are replaced with `[redacted]`

#### Scenario: A passage that ends with its sentence

- **WHEN** a passage ends with a full stop, a line break, or a word without a
  digit
- **THEN** nothing is replaced at its edge

#### Scenario: A heading

- **WHEN** a heading is a short identifier with a letter and a digit
- **THEN** the heading is sent unchanged

### Requirement: Candidate spans and overlap

A candidate SHALL be the complete detected token: a prefixed key includes its
prefix, a bearer or basic authorization candidate is the value after the
scheme, a private-key candidate is the whole block, and an entropy candidate is
the complete run. Overlapping candidates SHALL be reduced to non-overlapping
spans by earliest start and then longest span before allowlist checks.

#### Scenario: An authorization value with other characters

- **WHEN** an authorization value holds a character outside the usual token
  alphabet, or is quoted, or follows a line break or `%20`
- **THEN** the value is replaced up to the next space or quote, and no end of
  it is sent

#### Scenario: A token joined to a name

- **WHEN** a prefixed key follows an underscore or a dash, as in `id_AKIA…`
- **THEN** the key is replaced

#### Scenario: Prefixed and authorization values

- **WHEN** a passage holds a prefixed key or an authorization bearer value
- **THEN** the candidate covers the key with its prefix or the token after the
  scheme, and that whole span is what an allowlist pattern must match

#### Scenario: Overlapping candidates

- **WHEN** two detector rules find overlapping spans
- **THEN** only the earliest and then longest span is replaced and counted once

### Requirement: An overlapping candidate leaves nothing behind

A candidate that overlaps the chosen span and reaches past its end SHALL
extend that span, so that no part of a detected candidate is sent. The
extended span SHALL be one replacement, counted once, and SHALL be what an
allowlist pattern must match.

#### Scenario: A later candidate reaches further

- **WHEN** a candidate starts inside an earlier one and ends after it
- **THEN** one span from the start of the first to the end of the second is
  replaced and counted once, and nothing of either candidate is sent

#### Scenario: An allowlist pattern for part of an extended span

- **WHEN** an allowlist pattern matches one of two overlapping candidates and
  not the span they form together
- **THEN** the whole span is still replaced

### Requirement: The allowlist keeps safe values

A candidate SHALL be kept unchanged when a pattern in `redaction.allow` matches
the whole candidate as a complete regular-expression match. Other secret values
in the same passage SHALL still be redacted. The allowlist SHALL be empty
unless the configuration sets it.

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
- **THEN** the source block holds two `[redacted]` markers and the prompt tells
  the model not to guess the removed text

### Requirement: The reader is told

When at least one value is redacted in a request for a question, the terminal
chat SHALL show a visible note and `ask` SHALL write a warning containing the
number of values replaced and the name `redaction.allow`; the same warning SHALL
be in the JSON `warnings` list. The notice SHALL NOT contain a removed value.
When no value is redacted, no notice SHALL appear.

#### Scenario: A chat note

- **WHEN** a remote chat question redacts a value
- **THEN** the exchange shows a note naming the number of values replaced and
  `redaction.allow`

#### Scenario: A stopped answer

- **WHEN** the user stops an answer after a redacted prompt
- **THEN** the exchange still shows the redaction note

#### Scenario: An ask warning

- **WHEN** `ask --json` redacts two values
- **THEN** stderr and `warnings` carry the same sentence with the count and no
  secret text

#### Scenario: A failure after redaction

- **WHEN** a redacted prompt or sent re-ranking call is followed by no room, a
  model failure, a cut-off answer, or a stop
- **THEN** the warning is written before that outcome is reported

#### Scenario: A stop during the re-ranking call

- **WHEN** a re-ranking request with a replaced value has been sent and the
  question is stopped before its passages are reported
- **THEN** the terminal chat exchange shows the note and `ask` writes the
  warning, with the number of values replaced in that request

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
