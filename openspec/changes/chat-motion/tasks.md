# Tasks

## 1. The setting

- [ ] 1.1 Add a `tui` section with `motion` to the configuration; accept `full`, `subtle`, and `off`, leave an absent value absent, and refuse another value with the setting named; keep the section out of a save when it is absent. Test the three values, the absent case, and the refusal.
- [ ] 1.2 Show the effective level in `idxr config`'s text form, and the `tui` section in the JSON only when the file holds it. Test the text row for an absent and a set value, and the JSON for both.

## 2. The ticker

- [ ] 2.1 Add the motion state, the tick message with a generation and a frame, the start and stop rules, and an `Env` seam that turns the real ticker off in tests. Stop on the end of the animation, the end or stop of an answer, a new question, any screen change, and a level change. Test that an idle update schedules nothing, that a stale tick changes nothing, that the sequence ends, and that no tick follows the end of an answer.
- [ ] 2.2 Handle `tea.ColorProfileMsg` and record whether the terminal has color; add `github.com/charmbracelet/colorprofile` as a direct requirement if the comparison needs it. Test a no-color profile.

## 3. The waiting indicator

- [ ] 3.1 Put the text indicator at the start of the waiting sentence, with the frames `·`, `··`, `···`, and the level rules (`full` and `subtle` move, `off` is still). Test the frames, the still case, and that the indicator is visible at 40 columns. Relax the existing exact waiting-line assertions to a prefix plus an indicator check.

## 4. The marker

- [ ] 4.1 Fade the `▌` marker beside the newest question from the accent color to its normal color over four frames, and draw it normal at once with `subtle`, `off`, or no color. Test the first and last frames, that the line count never changes, and the no-color path.

## 5. The page jump

- [ ] 5.1 Move a page jump in three steps with `full`, directly with `subtle` or `off`, and assert the final position is the same. Test the intermediate position and the final equality.

## 6. The edges

- [ ] 6.1 Reset the motion state and increment the generation on every screen change: the source view, setup, indexing, workspaces, and quit. Test opening the source view during an animation.
- [ ] 6.2 Keep every frame within the panel: no row wider than the terminal at 40, 80, and 100 columns, and the panel height unchanged. Test each width.

## 7. Documentation

- [ ] 7.1 Add the setting and its three levels to the README in the prose for file-only settings, since it has no variable or flag row, and note that `off` keeps the waiting sentence and removes the movement. Check the anchors.

## 8. Verification

- [ ] 8.1 Run `gofmt -l cmd internal`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/tui ./internal/config ./cmd/idxr`.
- [ ] 8.2 Run `openspec validate chat-motion --strict` and `openspec validate --all --strict`.
