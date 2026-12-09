# Spec Delta

## ADDED Requirements

### Requirement: The question field wraps and grows

The question field SHALL wrap the typed text at the panel width and SHALL grow
with the text up to a bound, after which it SHALL keep its height and scroll
inside itself. `Enter` SHALL send the question, and `Alt+Enter` and `Ctrl+J`
SHALL insert a line break. The transcript SHALL shrink by the rows the field
takes, and a passage at the top of the window SHALL stay at the top.

#### Scenario: A long question is readable as it is typed

- **WHEN** text longer than one row is typed
- **THEN** it is shown on several rows, no row is wider than the terminal,
  and the cursor is at the end of the text

#### Scenario: The field stops growing at its bound

- **WHEN** text is typed past the bound
- **THEN** the field keeps its height and scrolls inside itself, and the
  transcript keeps its height

#### Scenario: Enter sends

- **WHEN** `Enter` is pressed and no answer is being written
- **THEN** the question is asked and the field is empty

#### Scenario: A line break

- **WHEN** `Alt+Enter` is pressed and more text is typed
- **THEN** the field starts a second line, and `Enter` sends the whole
  question with the break

#### Scenario: The transcript keeps its place

- **WHEN** the field grows while a passage is at the top of the window
- **THEN** that passage is still at the top of the window

### Requirement: Questions can be recalled

While the question field is focused, `Up` and `Down` SHALL walk the questions
this run asked, newest first, and SHALL keep the text being typed, so walking
back and forward restores it. The questions SHALL NOT be written to any file.
The paging keys SHALL keep moving the transcript, and the arrow keys SHALL keep
their meaning when the transcript is focused.

#### Scenario: The last question

- **WHEN** `Up` is pressed once after an answer
- **THEN** the field holds the question just asked

#### Scenario: The draft is kept

- **WHEN** `Up` is pressed while text is being typed and `Down` follows
- **THEN** the typed text is back in the field

#### Scenario: A repeated question is one entry

- **WHEN** the same question is asked twice in a row
- **THEN** the recall holds one entry for it

#### Scenario: Nothing carries over

- **WHEN** the tool is started again
- **THEN** the recall holds no question from the run before

#### Scenario: Paging still moves the transcript

- **WHEN** `PageDown` is pressed while the field is focused
- **THEN** the transcript moves a page and the field is unchanged

### Requirement: The panel says what is happening

While an answer is being written, the line under the input SHALL say so and
SHALL name the key that stops it.

#### Scenario: The waiting line

- **WHEN** an answer is being written
- **THEN** the line under the input says the answer is being written and names
  the key that stops it

### Requirement: The panel rows are aligned

The filter line, the input rows, the hints, and the status line SHALL start at
the same column, and no row SHALL be wider than the terminal. One rule SHALL
separate the transcript from the input.

#### Scenario: Alignment

- **WHEN** the chat is drawn
- **THEN** the rows below the transcript start at the same column and no row
  is wider than the terminal
