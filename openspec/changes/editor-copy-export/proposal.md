# Proposal

## Why

A citation or a good answer is trapped in the terminal. To put a citation in
a note, or keep an answer with its sources, the user retypes the path, the
line range, and the passage, and that copy loses the exact citation. There is
also no way to open the cited note at its line without leaving the interface
by hand.

## What Changes

- **Open a citation in the editor.** From the source view, `e` opens the
  Markdown file in `$EDITOR` (or `$VISUAL`) at the cited line, using the
  terminal's process suspension and resuming when the editor exits. A PDF
  page has no line text file, so the interface says so.
- **Copy a citation.** `y` copies the passage and its reference, in a small
  Markdown form: a quote and the path, locator, and heading. The tool tries
  the native clipboard commands it finds, then falls back to a `0600` file
  under the state directory and shows its path. No silent success when no
  clipboard exists.
- **Export an answer.** `w` writes the selected answer with its question and
  numbered sources to a Markdown file under the state directory, and shows
  the path. The same writer serves the command line.
- **`idxr ask --out FILE`.** The answer is still written to standard output as
  today; the file is an addition. `--json` keeps writing its document to
  standard output, and the Markdown export goes to the file. An existing file
  is refused unless `--force` is given, and the write is atomic.
- A new `internal/export` package holds the one Markdown form for a citation
  and a saved answer, so the terminal and the command cannot drift.

Out of scope: clipboard over OSC 52 on terminals that have no helper, editing
a PDF page, editor-specific line syntax beyond `+line`, formats other than
Markdown, and saving to a cloud or a sync service.

## Capabilities

### New Capabilities

- `answer-export`: the Markdown form of a citation and of a saved answer, and
  the rules for writing it to a file.

### Modified Capabilities

- `cited-chat`: the source view opens the editor, and the terminal can copy a
  citation and export an answer.
- `headless-commands`: `ask` can write its answer to a file with `--out`.

## Impact

- `internal/export`: the citation and answer Markdown, and the atomic file
  writer.
- `internal/clipboard`: the native clipboard commands and the file fallback.
- `internal/tui`: the keys, the editor command, the flash, the state
  directory, the hints, and the recorded screens.
- `internal/config`: `StateDir`, shared by the terminal, the session, and the
  doctor.
- `internal/session`: the state directory joins the folder check, so a folder
  that contains it is refused.
- `internal/doctor`: the same folder check as the session.
- `cmd/idxr/ask.go`: `--out`, `--force`, the folder and existing-file checks,
  the write after a successful answer, and the help and README examples.
- `README.md`: the keys, the editor, the clipboard fallback, and `--out`.
- No schema change, no new dependency, and no change to the index.
