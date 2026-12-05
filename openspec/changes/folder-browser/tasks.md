# Tasks

## 1. The browser panel

- [x] 1.1 Add `internal/tui/browse.go`: a panel model that holds the current directory, the visible entries (directories and the two action rows), the selected entry, and a scroll offset. It resolves an initial directory from the folder field, falling back to the nearest existing parent, the home directory, then the filesystem root. It never lists files.
- [x] 1.2 Handle the panel keys: `up`/`down`, `pgup`/`pgdn`, `enter` to enter a directory or choose the current one, and `esc` to close. Entering a symlinked directory stores the resolved path so a link to a parent cannot loop.
- [x] 1.3 Render the panel at a given width and height: the current directory shortened from the left in the header, the action rows, directory names clipped at the right, hidden directories dimmed, and a footer with the keys.
- [x] 1.4 Test the panel with a temporary directory tree: directories only, lexical order, hidden directories listed, unreadable entries skipped, entering and returning with `..`, choosing the current directory, cancelling, and symlink resolution.

## 2. Setup integration

- [x] 2.1 Open the panel with `ctrl+o` when the folder row is selected. While the panel is open, route every key to it; `esc` closes the panel and leaves the typed value, and the setup screen's own `esc` runs only after the panel is closed.
- [x] 2.2 On **Use this folder**, write the current directory into the folder field and return focus to the folder row. If the field cannot hold the path exactly, keep the panel open, restore the previous value, and show the reason. Keep the typed value when the panel is cancelled.
- [x] 2.3 Show the key in the folder row hint and the setup footer.
- [x] 2.4 Verify at 80 columns and at a small height that the panel stays within the terminal and that form keys do not leak while it is open.

## 3. The folder rules and the save

- [x] 3.1 Verify that a chosen folder goes through the existing checks: an empty value, a missing path, a file, and a folder that holds idxr's cache or configuration each produce the current problem message, and indexing does not start.
- [x] 3.2 Verify that confirming the setup screen still saves the folder to the configuration and opens the index for it, with the transcript reset when the folder changed.

## 4. Verification

- [x] 4.1 Run `gofmt -l .`, `go vet ./...`, `CGO_ENABLED=0 go build ./cmd/idxr`, `go test ./...`, `IDXR_E2E=1 go test ./cmd/idxr`, and `go test -race ./internal/tui`.
- [x] 4.2 Run `openspec validate folder-browser --strict` and `openspec validate --all --strict`.
