// Package clipboard puts text on the system clipboard through the native
// command the machine has, and writes it to a private file when there is
// none.
//
// It never reports a copy that did not happen: success means a helper exited
// with status 0, or the file was written. OSC 52 is not used, because a
// terminal that ignores it cannot say so.
package clipboard

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"idxr/internal/export"
)

// File is the Method of a result that was written to a file.
const File = "file"

// Result says where the text went.
type Result struct {
	// Method is the name of the helper that took the text, or File.
	Method string
	// Path is the file the text was written to; set only for File.
	Path string
}

// helper is one clipboard command and its arguments.
type helper struct {
	name string
	args []string
}

// helpers are tried in this order. xclip gets -silent so that it goes to the
// background at once instead of waiting in the foreground for the selection
// to be read.
var helpers = []helper{
	{"wl-copy", nil},
	{"xclip", []string{"-selection", "clipboard", "-silent"}},
	{"xsel", []string{"--clipboard", "--input"}},
	{"pbcopy", nil},
	{"clip.exe", nil},
}

// The time one helper gets, and the time its output pipes get after it exits
// or is killed, so a helper that forks cannot hold the call open.
const (
	helperTimeout = 2 * time.Second
	helperDelay   = 500 * time.Millisecond
)

// Copy puts text on the clipboard with the first helper that is installed
// and exits with status 0. When none does, it writes text to
// citation-<timestamp>.md under dir, which it creates with mode 0700; the
// file has mode 0600 and never replaces an existing one. The error is set
// only when no helper worked and the file could not be written either.
func Copy(ctx context.Context, text, dir string, now time.Time) (Result, error) {
	return CopyOutside(ctx, text, dir, "", now)
}

// CopyOutside is Copy for a caller that has an indexed folder: the fallback
// file is never created inside folder, by where its directory really is.
func CopyOutside(ctx context.Context, text, dir, folder string, now time.Time) (Result, error) {
	for _, h := range helpers {
		if run(ctx, h, text) == nil {
			return Result{Method: h.name}, nil
		}
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
	}
	path, err := export.WriteNew(dir, "citation", now, []byte(text), folder)
	if err != nil {
		return Result{}, fmt.Errorf("no clipboard command worked, and the file could not be written: %w", err)
	}
	return Result{Method: File, Path: path}, nil
}

// run gives text to one helper on standard input. The helper's output is
// not read: with no pipe, a helper that leaves a child holding its output
// open cannot keep Wait from returning.
func run(ctx context.Context, h helper, text string) error {
	path, err := exec.LookPath(h.name)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, helperTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, h.args...)
	cmd.Stdin = strings.NewReader(text)
	cmd.Stdout, cmd.Stderr = nil, nil
	cmd.WaitDelay = helperDelay
	return cmd.Run()
}
