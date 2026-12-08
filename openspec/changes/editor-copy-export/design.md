# Design

## Context

See `proposal.md` for the motivation.

The terminal keeps a selected citation and a finished answer in memory. In the
chat screen, the transcript holds `exchange` values: the question as typed,
the answer text, the hits in prompt order, and the cited numbers. The source
view holds one hit, its number, and the file path is the indexed root plus the
hit's relative path. The keys are handled in `updateChat` and `updateSource`;
`hints` is one line, and `statusLine` already carries the folder, counts, mode,
and model.

Bubble Tea v2 provides `tea.ExecProcess`, which pauses the program while a
child runs and resumes it afterwards. The CLI `ask` streams the answer to
standard output, builds an `askDocument` for `--json`, and knows the cited hits
from the answer's citations.

There is no clipboard code and no editor code today. This machine has no
clipboard helper and the terminal does not implement OSC 52, so the file
fallback is the path that will actually run here.

## Goals / Non-Goals

**Goals:**

- One Markdown form for a citation and for a saved answer.
- Open a Markdown citation at its line and resume the interface.
- Copy a citation, or say exactly where it was written when no clipboard
  exists.
- Export an answer from the terminal and from `ask --out`.
- Keep the existing standard output and JSON behavior unchanged.

**Non-Goals:**

- Clipboard over OSC 52, or a clipboard daemon.
- Editing a PDF page.
- Editor-specific line syntax beyond `+line`.
- Formats other than Markdown.
- Writing into the indexed folder by default.

## Decisions

### One export package

`internal/export` holds the data and the text:

```go
type Source struct {
    Number  int
    Path    string
    Locator string
    Heading string
    Text    string
}
type Answer struct {
    Question string
    Answer   string
    Sources  []Source
}
func Citation(s Source) string
func Markdown(a Answer) string
func Write(path string, data []byte, force bool) error
```

A citation is a reference line and a quote:

```
`pricing.md`, lines 14-38, Pricing / Floor
> The floor is twenty dollars a month.
> Every account pays it.
```

A saved answer is:

```
# <question>

<answer>

---

## Sources cited

- [1] `pricing.md`, lines 14-38, Pricing / Floor
  > The floor is twenty dollars a month.
- [3] `notes/floor.md`, lines 2-3, Floor
  > Twenty dollars is the minimum.
```

- A source is `Number: n`, `Path: h.Path`, `Locator: h.Locator()`,
  `Heading: h.HeadingPath`, `Text: h.Text`; the display en dash is not used in
  the file. The list keeps the citation numbers, so a gap such as 1 and 3 stays
  a gap and no label points at a different source.

- Single-line values (the question heading, path, locator, heading) go
  through `safetext.Line`. The answer body and the passage go through
  `safetext.Display`, which keeps their newlines and tabs, so paragraphs and
  code fences survive; control characters become visible symbols.
- The passage is split on newlines and each line is prefixed with `> `, so a
  blank line becomes `>`. It is cut at 1000 runes with `safetext.Truncate`,
  which cuts at a rune boundary and marks the cut.
- A heading is omitted when empty. A code span is built with a backtick run
  longer than any run in the value, so a path or heading that contains a
  backtick keeps one span.
- The sources are the cited passages the answer was shown. When the model
  cites none, the interface already shows every retrieved passage and warns
  about it; the export lists those same passages.
- A finished answer is read back before it is returned. If its Markdown would
  break the source list, it is written as a quote; if that fails, as an
  indented code block; if even that fails, it is left out with a note. A line
  that is only a list marker is escaped inside the quote, because an empty
  item followed by a blank line ends the list item in a viewer.
- The file is UTF-8 and ends with one newline. The question keeps the text the
  user typed, including any filter.

### Writing is atomic and private

`export.Write` creates the destination directory with mode 0700 when it is
missing. Without `force` it reserves the destination with
`OpenFile(O_CREATE|O_EXCL, 0600)`, so two runs cannot both pass an existence
check; it then writes a temporary file in the directory with mode 0600, closes,
and renames it over the reserved name. With `force`, one `os.Rename` replaces
the old file. There is no remove-first path.

`WriteOutside` adds the indexed folder, and `WriteNew` names a new file by the
clock for the terminal. `WriteOutside` holds the folder rule against the
directory it opens, not against the path text, so a link or a directory
swapped on the way cannot lead inside; `Write` is the same writer with no
folder. A destination that is a directory, a device, a pipe, or a path ending
in a separator is refused.

The terminal and the command use this one writer, so "refuse an existing file"
and the mode are the same in both. `Write` alone has no folder; the caller
passes it through `WriteOutside`.

### The source view opens the editor

From the source view, `e` acts on the selected hit:

- a Markdown hit: the path is the indexed root plus the hit path, and the line
  is `FirstLine`. The editor is `$EDITOR`, else `$VISUAL`, split with
  `strings.Fields` so a value such as `vim -u NONE` keeps its arguments; a
  quoted editor value is not split, and the README states that. The command is
  `editor +<line> <path>`; no shell is involved. The file is checked first: a
  path that is gone, or an empty root, is a flash message and no run.
- a PDF hit: nothing runs. The flash says a page cannot be opened in a line
  editor.
- no editor: the flash says to set `$EDITOR` or `$VISUAL`.

The command runs through `tea.ExecProcess`, which suspends the interface and
resumes it when the editor exits. A failure is a flash message; the source view
stays open. The editor key does nothing while an answer is still arriving, and
a successful editor run reads the cited file again before the view returns, so
an edit is visible at once. The source view draws the flash in its own footer,
because it has no status line; the chat screen draws it in the hint row.

The app gets an unexported `execEditor` field, defaulting to `tea.ExecProcess`,
so a test can record the command without launching an editor.

### Copy uses a helper or a file

`internal/clipboard`:

```go
type Result struct {
    Method string // the helper, or "file"
    Path   string // set for the file fallback
}
func Copy(ctx context.Context, text, dir string, now time.Time) (Result, error)
```

- Try in order: `wl-copy`, `xclip -selection clipboard -silent`, `xsel
  --clipboard --input`, `pbcopy`, `clip.exe`. Each is found with
  `exec.LookPath`, runs with a 2-second timeout and the text on standard
  input, and the first exit 0 wins. `-silent` keeps `xclip` from staying in
  the foreground until the selection is read. Standard output and error are
  not captured into a pipe, and `WaitDelay` is set, so a helper that forks
  cannot hold the call open. `clip.exe` reads the console code page; the
  README says a non-ASCII copy may garble there.
- If none works, create `dir` with mode 0700, write
  `citation-<timestamp>.md` under it with mode 0600, and return
  `Method: "file"`, `Path: ...`. A name that exists gets a numeric suffix, so
  two copies in one second do not collide.
- If every helper fails and the file cannot be written, the result is an error
  and the flash says the citation could not be copied or saved.
- No success is reported unless a helper exited 0 or the file was written.
- OSC 52 is not attempted. It cannot report success, and this terminal ignores
  it, so a "copied" message would be false.

The terminal copy key is `y`, in the transcript with a citation selected and in
the source view. With no citation selected it does nothing and reports nothing.
It runs `clipboard.Copy` in a `tea.Cmd`, not in `Update`, so a helper that waits
for the timeout does not freeze the screen; the result comes back as a message
and sets the flash to `copied` or `clipboard unavailable; wrote <path>`.

### The terminal exports an answer

`w` in the transcript exports only a finished prose answer that is not
partial: `state == stDone`, `body == bodyProse`, non-empty text, and
`!ex.partial`. `exchange` gains a `partial` flag, set by `conclude` when the
answer was stopped, cut at the size limit, or ended by a stream error, so a
partial answer can never pass the guard. It builds `export.Answer` from the
question, the answer, and the cited hits, writes a new file
`<state>/idxr/exports/answer-YYYYMMDD-HHMMSS.md`, and flashes the path. A name
that already exists gets a numeric suffix; the terminal never overwrites. A
selected exchange that is passages, a refusal, nothing, a partial answer, or a
notice flashes `there is no answer to export`. The clock is an `App` field so a
test can fix the name; the stopped and too-long cases join the outcome tests.

### The state directory

The two terminal files live under the user state directory:

- `$XDG_STATE_HOME/idxr`, when it is set and absolute;
- otherwise `~/Library/Application Support/idxr` on macOS, the user
  configuration directory under `idxr` on Windows, or `~/.local/state/idxr` on
  Linux.

`config.StateDir()` resolves it once, in the shared configuration package, from
`os.Getenv` and `os.UserHomeDir`, with a relative `XDG_STATE_HOME` ignored as
the mail data directory already does. The TUI and the command call it; tests
use `t.Setenv` for `HOME` and `XDG_STATE_HOME`, so no real directory is touched.
`session.CheckFolder` takes the state directory beside the cache and
configuration directories, and `internal/doctor` uses the same three, so
`idxr index`, the setup screen, and `idxr doctor` agree. A folder that contains
the state directory is refused.

The CLI's `--out` takes any path outside the indexed folder; it does not use
this directory.

### The terminal keys and the flash

- `y` copies the selected citation.
- `w` exports the selected answered exchange.
- `e` opens the cited Markdown file at its line.

`App` gains `flash string`, shown in the hint row with `elideMiddle` so a long
path keeps its file name, and cleared when the next key is pressed; while it is
shown the keys are hidden, which the interface accepts. The status line keeps
the model identity unchanged. The source view draws the flash in its existing
footer line, replacing the keys there, so the source body keeps its height; all
three footer variants (live, stale, loading) gain `e` and `y`. The hints gain
the keys:

- transcript: `j/k source · [/] answer · y copy · w export · enter open · esc
  back`;
- source: `e edit · y copy · j/k scroll · g cited passage · G end · esc back`.

The input-focus hint does not gain keys; `y`, `w`, and `e` type letters there.
The 80-column screen is tested; a hint or flash that does not fit is
middle-elided, not wrapped. Async copy and export results set the flash when
they arrive, after the key that cleared it.

### `ask --out` is additive

- New flags: `--out FILE` and `--force`, with `flag.Visit` used to tell an empty
  `--out` from no flag. The usage checks run before `e.open`: `--force` without
  `--out`, an empty `--out`, and `--out -` are exit 2. A leading `~` is
  expanded as the folder argument is.
- After the session opens and before the `!noIndex` block, the destination is
  resolved to an absolute path and through its longest existing prefix with
  `index.ResolveExisting`, so a symlink cannot lead inside. A path inside the
  indexed folder is refused with exit 2 and a message naming the folder; an
  existing file without `--force` is refused with exit 1 and says the file
  exists. The command makes this check early; `WriteOutside` holds the same
  folder rule against the opened directory, so the two cannot disagree.
- When the outcome is answered, build the same `export.Answer` from the
  question, the answer, and the cited hits, and call
  `export.WriteOutside(path, data, force, sess.RootPath)`. The file is written
  before the answer is printed; a failed write does not suppress the answer.
- Standard output is unchanged: the answer in text mode, the JSON document
  with `--json`. The file is an addition.
- A write failure is reported, the answer is still printed, the JSON document
  (if any) carries the error, and the status is 1.
- A question that ends without an answer writes no file and keeps its normal
  status.
- `askHelp` and the README show the flag, `--force`, the folder rule, the `~`
  and `-` handling, and the interaction with `--json`. The README examples
  stay within the process test's two JSON blocks; an executed `sh` example uses
  `--force` or a path relative to its fresh working directory, never a fixed
  path that already exists.

## Risks / Trade-offs

- **The clipboard rarely works on this machine.** The fallback file is the
  normal path here; the message names it, and the README says why. `xclip` is
  started with `-silent`, and the helper output is not captured, so a forked
  helper cannot hold the call.
- **`+line` is not universal.** It fits vi, vim, nano, and several others; an
  editor that wants another form opens the file without the line. A quoted
  `$EDITOR` value is not split; the README states both.
- **The export can be large.** A passage is capped at 1000 runes, and the
  sources are the ones the answer was shown, which may be every retrieved
  passage when the model cited none.
- **A stale citation opens the current file.** That is the point of the
  editor; the source view still marks the stale text.
- **A write failure does not hide the answer.** The file is written before the
  answer is printed; a failure leaves the answer on standard output, the file
  absent, and the status 1, and the JSON document carries the error.
- **A partial answer is not exported.** `exchange` marks a stopped, too-long,
  or broken stream answer, and `w` refuses it; the text stays on screen.
- **The refusal is race-safe.** Without `--force`, the destination is reserved
  with `O_CREATE|O_EXCL`; two runs cannot both pass the check.
- **The state directory joins the folder check.** `config.StateDir` is shared
  by the TUI, the session, and the doctor, so an export cannot land inside the
  corpus.
- **A model answer can contain its own headings and fences.** The export adds
  a `Sources cited` heading after a rule; a duplicate heading is possible but
  the file stays valid Markdown. A quoted passage is prefixed line by line, so
  its fences stay inside the quote.

## Testing

- Export: a citation with and without a heading; an answer with paragraphs and
  a code fence; sources with a gap in the citation numbers; a long passage;
  control characters made visible; the trailing newline; a backtick in a path;
  the atomic writer, a missing directory, an existing file, `--force`, a failed
  write, and two writes without `--force` in one test.
- Clipboard: each helper in a temporary PATH with a fake command; the `xclip`
  argument list including `-silent`; the fallback directory created, the file
  and its mode; a collision in the same second; no helper at all; a helper that
  fails; both failing.
- Editor: the command builder for `$EDITOR`, `$VISUAL`, arguments, a path with
  spaces, and a line; a PDF; no editor; a missing file; the fake `execEditor`
  in the key test.
- Terminal: `y` in both places and with no selection, `w` on prose, on
  passages, on a refusal, on a stopped answer, on a too-long answer, and on an
  empty one; `e` on Markdown and PDF; the flash in the chat hint row and the
  source footer at 80 columns; the hints; the status line still names the
  model; the clock-fixed export name; the recorded goldens
  `answer_80`, `rail_80`, `rail_120`, `source_markdown`,
  `source_markdown_scrolled`, `source_pdf`, `status_80`, `filters_80`, and
  `program_*`, and the two end-to-end screens `e2e_keyword.txt` and
  `e2e_local.txt` with `-update`.
- CLI: `--out` alone and with `--json`, an existing file, `--force`, no answer,
  a write failure, a destination inside the folder, a symlink into it, a
  `--out -`, an empty `--out`, `--force` without `--out`, `~` expansion, and
  the help/README. The JSON key set is unchanged.
- Unit tests live in `internal/export/export_test.go`,
  `internal/clipboard/clipboard_test.go`, and added cases in
  `internal/tui/*_test.go`, `internal/session/*_test.go`, and
  `cmd/idxr/ask_test.go` or `headless_test.go`.
- Verification: `gofmt`, `go vet`, build, `go test ./...`, end-to-end, race,
  and the OpenSpec validation.

## Decisions made during implementation

These were open when the work started, or turned up in it. Each was decided
without asking and is recorded here.

- **The state directory can be overridden.** `tui.Env`, `session.Options`,
  `doctor.Options`, and the command environment carry a `StateDir`; empty
  means `config.StateDir()`. The cache directory already works this way, and
  it keeps every test out of a real directory. One test of each kind still
  goes through `XDG_STATE_HOME` and `HOME`.
- **A machine with no state directory is not refused.** With no home
  directory `config.StateDir()` is an error. The folder check then has no
  directory to compare and passes, and `y` and `w` say that there is no state
  directory instead of writing somewhere relative.
- **The files go to `citations/` and `exports/` under `StateDir()`**, which
  already ends in `idxr`: `~/.local/state/idxr/exports/answer-….md`.
- **The folder rule goes by where a path really is.** `index.Contains` resolves
  symbolic links in the existing part of the path and also compares every
  existing directory above it with the folder as a file, so another name for
  the folder (letter case, a second mount) is still the folder. The terminal
  asks it each time it writes, because a link can appear under the state
  directory after the folder was opened; `ask --out` asks it before the run
  and again just before the write.
- **`--out` never writes through a link at the destination.** The design
  resolved the whole path. With `--force` that would replace the target of a
  link planted at the destination in a shared directory. Only the directory
  is resolved; the last name is not. A link there is an existing file without
  `--force` and is replaced, as a link, with it. A link that points into the
  folder is still refused as inside the folder, and a link to a directory is
  a directory.
- **`--out` naming a directory is a usage error (status 2)**, with or without
  `--force`.
- **An answer cut off at the size limit is not written by `--out`.** It is
  printed with its warning and status 0 as before, and a second warning says
  the file was not written. The terminal refuses to export a partial answer,
  and the two now agree; the spec's "after it is complete" is read the same
  way.
- **`--no-index` with no index fails on the missing index first.** The
  destination checks run after the session opens, as designed, so they cannot
  come before that failure.
- **`ask --out` says `wrote <path>` on standard error**, unless `--quiet`.
- **`export.Write` syncs the temporary file before the rename**, removes its
  own empty reservation when the write fails, and refuses a directory.
  `export.ErrExists` matches `fs.ErrExist`. `export.WriteNew` holds the
  clock-named, never-overwriting file name for both the clipboard fallback
  and `w`, so the clipboard package writes through the same writer.
- **A heading in the reference line is plain text**, as in the examples, and
  is put in a code span only when it holds a backtick. A code span whose
  value starts or ends with a backtick is padded with a space, as Markdown
  requires.
- **A quoted passage loses blank lines at its ends and trailing spaces on its
  lines.** Its inner line breaks, tabs, and fences are kept.
- **A saved answer with no source has no `Sources cited` section.**
- **The source is read again after the editor exits.** A file the editor
  changed is then shown as changed, with the stale notice, instead of as the
  indexed text.
- **An editor that is not installed is reported before the interface is
  suspended**, as `the editor could not be started: <name>`.
- **The editor is given a path that was looked up through the folder root.**
  The path comes from the index. A path that is not local, leaves the folder
  through a link, or is not a regular file is reported as gone. The editor
  gets the absolute path, which cannot be read as an option.
- **A copy that is cancelled reports an error** and does not fall back to the
  file.
- **The flash texts**: `copied`, `clipboard unavailable; wrote <path>`,
  `exported <path>`, `there is no answer to export`, and one line for each
  editor refusal. A path under the home directory is shown with `~`.
- **The stale source footers read `j/k scroll`**, not `↑/↓ scroll`, so that
  `e edit · y copy` fits at 80 columns.
- **The folder refusal names `XDG_STATE_HOME`** beside the other two
  variables.
- **Test files.** The terminal cases are in `internal/tui/actions_test.go` and
  the command cases in `cmd/idxr/out_test.go`. A fifth terminal run,
  `TestEndToEndEditorCopyExport`, drives the three keys in a real terminal
  with a fake editor that reads from it; its screens are asserted and not
  recorded, because the file names carry the time.

### After the security review

An independent review of the finished change confirmed two faults and
several smaller ones. All were fixed, and each has a test.

- **The write holds the folder rule against an open directory.** The review
  showed that a parent directory swapped for a link into the folder, between
  the check and the write, put the `--out` file inside the folder.
  `export.WriteOutside(path, data, force, folder)` now opens the deepest
  existing directory of the path once, checks that handle by walking its
  `..` entries up to the root of the file system and comparing each with the
  folder, creates each missing directory inside a directory that is already
  open and checked, and creates, writes, and renames the file through the
  open directory (`os.Root`). `export.Write` is the same writer with no
  folder. `ask --out`, `w`, and the clipboard fallback
  (`clipboard.CopyOutside`) pass the folder. On a system that is not Unix
  the handle cannot be asked for its parents, and the check goes by the
  resolved name. A test swaps the parent in a loop and requires both
  outcomes to occur and the folder to stay empty.
- **A destination that is not a file is refused**: a pipe, a device, or a
  socket, with or without `--force`, as a usage error. So is an `--out` that
  ends with a path separator.
- **An export is checked as a viewer reads it.** The review showed that an
  answer ending in an open fence or an HTML comment hid the source list, and
  that a note's heading could put a link or an image in the reference line.
  The answer and every passage now pass through `neutral`, which writes tags,
  comments, and images outside code as character references, and, when the
  text defines a link reference, the bracket that starts a line as well.
  What is code is decided by the Markdown parser the terminal already uses
  (goldmark, no new dependency), and the text is parsed again until nothing
  changes, because making one character literal can change what is code
  after it. An answer that ends inside its own code block gets a closing
  fence. The finished file is read back: it must end with the rule, the
  heading, and one list item per source that starts with its label as text
  and holds only the reference and the quote, and it must hold no tag, no
  image, and no reference definition. A file that does not is written again
  with the answer as a quote and the labels escaped (`\[1\]`).
- **Single-line values are text.** The question, the locator, and a heading
  without a backtick are written with Markdown's special characters
  escaped; `Pricing / Floor` is unchanged. An empty path is written as
  `(no file)`.
- **Parsing is bounded.** A text nested more than 64 levels deep, longer
  than 2 MiB, or holding enough link openings or definitions to make the
  parser's work quadratic is not parsed: everything active in it is made
  literal, code included, and the answer is written as a quote. The largest
  answer the pipeline keeps, made of the worst text found, is exported in
  under two seconds, and the terminal builds the file in its command, not
  in `Update`.
- **`e` waits for a running answer.** The editor takes the terminal and the
  event loop; while an answer is being written the key says so and opens
  nothing.
- **Not changed:** a file written into a directory that another user owns can
  be removed or replaced by that user. The README says to name a directory
  of your own.
