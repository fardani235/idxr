# Spec Delta

## MODIFIED Requirements

### Requirement: Questions can be recalled

While the question field is focused, `Up` and `Down` SHALL walk the questions
this run asked, newest first, and SHALL keep the text being typed, so walking
back and forward restores it. The recall list SHALL NOT be written to any file;
a question kept in a stored conversation is written there, as the sessions
capability says. The paging keys SHALL keep moving the transcript, and the
arrow keys SHALL keep their meaning when the transcript is focused.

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

### Requirement: A citation can be copied

From the transcript or the source view, a key SHALL copy the selected citation
in the export form. It SHALL try the clipboard helpers it finds. When none
works, it SHALL write a 0600 file under the state directory, whose path is
outside the indexed folder, and show its path. It SHALL NOT report a copy that
did not happen. A citation taken from a stored conversation SHALL copy the
reference line only, because the passage is not stored.

#### Scenario: A clipboard helper is available

- **WHEN** a supported clipboard command is on the path
- **THEN** the citation is copied and the interface says so

#### Scenario: No clipboard helper is available

- **WHEN** no supported clipboard command works
- **THEN** the citation is written to a file and the interface shows the path

#### Scenario: No citation is selected

- **WHEN** the copy key is pressed with no citation selected
- **THEN** nothing is copied and no success is reported

#### Scenario: A stored citation

- **WHEN** a citation of a resumed conversation is copied
- **THEN** the text is the reference line, with no passage quote
