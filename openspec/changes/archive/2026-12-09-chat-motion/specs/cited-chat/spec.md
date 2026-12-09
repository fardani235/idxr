# Spec Delta

## ADDED Requirements

### Requirement: The waiting line moves

While an answer is being written and motion is on, the waiting line SHALL show
a moving text indicator at the start of its sentence. With motion `full` or
`subtle` it SHALL move; with `off` it SHALL be still. The line SHALL stay one
row, and the indicator SHALL remain visible when the terminal is narrow.

#### Scenario: Moving

- **WHEN** an answer is being written and motion is not `off`
- **THEN** the waiting line shows a text indicator at its start that changes on
  each frame

#### Scenario: Still

- **WHEN** motion is `off`
- **THEN** the waiting line is the same on every frame

#### Scenario: Narrow

- **WHEN** the terminal is 40 columns wide
- **THEN** the waiting line is one row, no wider than the terminal, and the
  indicator is still visible

### Requirement: The newest answer is marked

When an answer is added, motion is `full`, and the question's marker is in the
window, the marker SHALL be drawn in the accent colour and SHALL return to its
normal colour over a few frames, without changing the number of lines the
exchange takes. With motion `subtle` or `off`, on a terminal that reports no
colour, or with the marker above the window, it SHALL be drawn normal at once.

#### Scenario: The marker fades

- **WHEN** an answer arrives with motion `full` and its marker in the window
- **THEN** its first frame draws the marker in the accent colour and a later
  frame draws it in the normal colour

#### Scenario: The marker is above the window

- **WHEN** a tall answer follows the bottom and its marker is above the window
- **THEN** no fade is drawn and no frame is scheduled

#### Scenario: The line count does not change

- **WHEN** the marker fades
- **THEN** the exchange takes the same number of lines in every frame

#### Scenario: Subtle, off, and no colour skip the fade

- **WHEN** motion is `subtle` or `off`, or the terminal reports no colour
- **THEN** the marker is normal on its first frame

### Requirement: A page jump moves

A page jump SHALL move the transcript in a few steps when motion is `full`, and
SHALL move it directly when motion is `subtle` or `off`. The final position
SHALL be the same in every case.

#### Scenario: A stepped jump

- **WHEN** a page is requested with motion `full`
- **THEN** the window passes through an intermediate position before the final
  one

#### Scenario: The same end

- **WHEN** the same page is requested with motion `off`
- **THEN** the final position equals the animated one

### Requirement: Motion runs only while something moves

The screen SHALL NOT repaint while nothing moves. A running animation SHALL
stop when it finishes, when the answer ends or is stopped, when a new question
starts, and when the screen changes. Every frame SHALL stay within the panel
width and height.

#### Scenario: Idle

- **WHEN** the screen is still
- **THEN** no repaint is scheduled

#### Scenario: The answer ends

- **WHEN** the answer completes or is stopped
- **THEN** the animation stops and the screen stops repainting

#### Scenario: Another screen

- **WHEN** the source view, the setup screen, or the indexing screen opens
- **THEN** the animation stops and its next frame cannot draw there

#### Scenario: Within the panel

- **WHEN** a frame is drawn
- **THEN** it is no wider and no taller than the panel

### Requirement: Motion without colour

On a terminal that reports no colour, the text indicator SHALL still move and
the marker SHALL NOT be coloured.

#### Scenario: No colour

- **WHEN** the terminal reports no colour
- **THEN** the waiting indicator still moves and the newest marker is normal at
  once

## MODIFIED Requirements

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
- **THEN** the transcript moves a page, in a few steps with motion `full` and at
  once otherwise, and the field is unchanged
