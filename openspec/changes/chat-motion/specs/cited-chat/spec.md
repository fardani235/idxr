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

When an answer is added and motion is `full`, the marker beside the newest
question SHALL be drawn in the accent colour and SHALL return to its normal
colour over a few frames, without changing the number of lines the exchange
takes. With motion `subtle` or `off`, or on a terminal that reports no colour,
the marker SHALL be drawn normal at once.

#### Scenario: The marker fades

- **WHEN** an answer arrives with motion `full`
- **THEN** its first frame draws the marker in the accent colour and a later
  frame draws it in the normal colour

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
