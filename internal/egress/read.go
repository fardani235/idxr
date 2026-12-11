package egress

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

// ReadLimit is how many entries Last returns at most.
const ReadLimit = 5

// tailBytes is how much of the end of a file the reader looks at. It holds
// many more lines than ReadLimit, and keeps a file that grew past the cap,
// however large, from being read whole.
const tailBytes = 64 << 10

// Tail is what the reader found.
type Tail struct {
	// Exists says the current or the previous file is there.
	Exists bool
	// Entries are the last entries, oldest first, at most ReadLimit.
	Entries []Entry
	// Damaged counts the lines among the newest ones that could not be read:
	// a line that is not an entry, a line cut short by a write or a
	// rotation, and a line over the length a writer produces.
	Damaged int
	// Bytes is how many bytes the files it read hold, so a caller can tell
	// an empty log from one whose lines could not be read.
	Bytes int64
}

// Last reads the last ReadLimit entries of the log in the state directory
// dir, oldest first: from the current file, and from the previous one when
// the current holds fewer. It reads only: it takes no lock, changes no mode,
// and creates nothing, the directory included. It never follows a symbolic
// link to a log file, and never waits on a named pipe.
//
// A missing file is not an error. A file that exists and cannot be opened or
// read is, and Tail still holds what the other file gave.
func Last(dir string) (Tail, error) {
	var t Tail
	if dir == "" {
		return t, nil
	}
	var newest []Entry // newest first
	for _, name := range []string{FileName, PreviousName} {
		if len(newest) >= ReadLimit {
			break
		}
		lines, exists, size, err := tail(filepath.Join(dir, name))
		if exists {
			t.Exists = true
		}
		t.Bytes += size
		if err != nil {
			reverse(newest)
			t.Entries = newest
			return t, err
		}
		for i := len(lines) - 1; i >= 0 && len(newest) < ReadLimit; i-- {
			e, ok := parse(lines[i])
			if !ok {
				t.Damaged++
				continue
			}
			newest = append(newest, e)
		}
	}
	reverse(newest)
	t.Entries = newest
	return t, nil
}

// tail returns the complete lines at the end of the file at path, oldest
// first, and an incomplete last line as one more line, so it is counted as
// damaged. Only the last tailBytes are read; a line cut by the start of that
// window is left out, unless the cut part is longer than any line a writer
// produces, in which case it is counted as damaged.
func tail(path string) (lines [][]byte, exists bool, size int64, err error) {
	if _, err := os.Lstat(path); err != nil {
		if isNotExist(err) {
			return nil, false, 0, nil
		}
		return nil, true, 0, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|openFlags, 0)
	if err != nil {
		if isNotExist(err) {
			// Renamed by a rotation between the look and the open.
			return nil, false, 0, nil
		}
		return nil, true, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, true, 0, err
	}
	size = info.Size()
	if !info.Mode().IsRegular() {
		return nil, true, size, errNotRegular
	}
	start := max(size-tailBytes, 0)
	buf := make([]byte, size-start)
	n, err := f.ReadAt(buf, start)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, true, size, err
	}
	buf = buf[:n] // a file truncated meanwhile is shorter
	if start > 0 {
		// The window usually begins inside a line. That partial line is cut
		// at the first newline and not counted: a log larger than the window
		// always has one. A window with no newline at all, or a cut part
		// longer than any line a writer produces, is one unreadable line; it
		// is counted, so it is not invisible.
		prev := make([]byte, 1)
		atBoundary := false
		if k, err := f.ReadAt(prev, start-1); k == 1 && (err == nil || errors.Is(err, io.EOF)) && prev[0] == '\n' {
			atBoundary = true
		}
		if !atBoundary {
			if i := bytes.IndexByte(buf, '\n'); i >= 0 {
				if i+1 > maxLineBytes {
					lines = append(lines, nil)
				}
				buf = buf[i+1:]
			} else {
				lines = append(lines, nil)
				buf = nil
			}
		}
	}
	for len(buf) > 0 {
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			lines = append(lines, buf)
			break
		}
		lines = append(lines, buf[:i])
		buf = buf[i+1:]
	}
	// A last line without its newline was cut short. It is kept apart from
	// the complete ones by keeping its own form: parse refuses a line that
	// does not hold a whole object, and a whole object without a newline is
	// still a line that was being written.
	if n := len(lines); n > 0 && !endsWithNewline(f, size) {
		lines[n-1] = nil
	}
	return lines, true, size, nil
}

// endsWithNewline reports whether the file of the given size ends with a
// newline.
func endsWithNewline(f *os.File, size int64) bool {
	if size == 0 {
		return true
	}
	b := make([]byte, 1)
	n, err := f.ReadAt(b, size-1)
	return n == 1 && (err == nil || errors.Is(err, io.EOF)) && b[0] == '\n'
}

// parse reads one line as an entry. A line that is too long, not an object,
// or without a known kind or a time is not an entry.
func parse(line []byte) (Entry, bool) {
	if len(line) == 0 || len(line) > maxLineBytes {
		return Entry{}, false
	}
	var e Entry
	if err := json.Unmarshal(line, &e); err != nil {
		return Entry{}, false
	}
	switch e.Kind {
	case KindChat, KindRerank, KindEmbed:
	default:
		return Entry{}, false
	}
	if e.Time.IsZero() || e.Passages < 0 || e.Tokens < 0 {
		return Entry{}, false
	}
	e.Time = e.Time.UTC().Truncate(time.Second)
	return e, true
}

func reverse(s []Entry) {
	for i, j := 0, len(s)-1; i < j; i, j = i+1, j-1 {
		s[i], s[j] = s[j], s[i]
	}
}
