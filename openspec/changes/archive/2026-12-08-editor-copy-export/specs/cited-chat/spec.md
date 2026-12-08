# Spec Delta

## ADDED Requirements

### Requirement: The source view opens the editor

From the source view, a key SHALL open the cited Markdown file at its cited
line in `$EDITOR` or `$VISUAL`, suspend the interface, and resume after the
editor exits. A PDF citation SHALL say that it cannot be opened in a line
editor. An editor that is unset or fails, or a file that is gone, SHALL leave
the view open and say why in the view. The editor SHALL not open while an
answer is being written, and the cited file SHALL be read again after the
editor exits.

#### Scenario: A Markdown citation opens at its line

- **WHEN** the user presses the edit key on a Markdown citation
- **THEN** the editor opens the file at the cited line, and the interface
  resumes when it exits

#### Scenario: A PDF citation

- **WHEN** the user presses the edit key on a PDF citation
- **THEN** the view says a page cannot be opened in a line editor

#### Scenario: No editor is set

- **WHEN** both `$EDITOR` and `$VISUAL` are empty
- **THEN** the view stays open and says which variable to set

#### Scenario: An answer is being written

- **WHEN** the edit key is pressed while an answer is still arriving
- **THEN** no editor opens

#### Scenario: The editor exits

- **WHEN** the editor exits without an error
- **THEN** the cited file is read again and the view shows the current text

### Requirement: A citation can be copied

From the transcript or the source view, a key SHALL copy the selected citation
in the export form. It SHALL try the clipboard helpers it finds. When none
works, it SHALL write a 0600 file under the state directory, whose path is
outside the indexed folder, and show its path. It SHALL NOT report a copy that
did not happen.

#### Scenario: A clipboard helper is available

- **WHEN** a supported clipboard command is on the path
- **THEN** the citation is copied and the interface says so

#### Scenario: No clipboard helper is available

- **WHEN** no supported clipboard command works
- **THEN** the citation is written to a file and the interface shows the path

#### Scenario: No citation is selected

- **WHEN** the copy key is pressed with no citation selected
- **THEN** nothing is copied and no success is reported

### Requirement: An answer can be exported

From the transcript, a key SHALL write the selected answered exchange in the
export form to a new file under the state directory and show its path. It SHALL
NOT export a question with no answer, a partial answer, or an exchange that is
not prose.

#### Scenario: An answered question

- **WHEN** the user presses the export key on an answered exchange
- **THEN** a new file holds the question, the answer, and its sources, and the
  interface shows the path

#### Scenario: No answer

- **WHEN** the selected exchange holds passages, a refusal, or no text
- **THEN** nothing is written and the interface says there is no answer
