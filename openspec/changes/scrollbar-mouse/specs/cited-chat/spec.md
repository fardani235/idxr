# Spec Delta

## ADDED Requirements

### Requirement: The scrollbar takes the mouse

A click on the scrollbar track SHALL move a page toward the click, a drag of
the thumb SHALL scroll with the pointer, and a click elsewhere SHALL do
nothing. The wheel SHALL keep scrolling the page.

#### Scenario: A track click

- **WHEN** the user clicks the track above or below the thumb
- **THEN** the transcript or the source moves a page toward the click

#### Scenario: A thumb drag

- **WHEN** the user presses the thumb and moves the pointer
- **THEN** the page scrolls with the pointer, and releasing ends the drag

#### Scenario: A click elsewhere

- **WHEN** the user clicks outside the scrollbar column
- **THEN** nothing scrolls
