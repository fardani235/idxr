// Package egress keeps a local record of the requests that left the machine
// for a model endpoint: one JSON object per line in egress.log in the state
// directory.
//
// A line says when a request was made, from which workspace, to which
// endpoint and model, what kind of request it was, how many passages or texts
// it carried, and an estimate of its tokens. It never holds the text of the
// request: a question appears only as the SHA-256 hash of the cleaned
// question, and no passage, note, or answer is written in any form.
//
// The record is best effort. A line that cannot be written is dropped and the
// request it describes goes on: the log never fails an answer or an index
// run. The file is private (mode 0600, set on every open for writing). On
// Linux, macOS, and the BSDs it is never opened through a symbolic link, and a
// file with a second hard link is refused. It is bounded: at MaxBytes it is
// renamed to egress.log.1, replacing the previous one.
//
// The package decides nothing about locality. The caller hands out a
// recorder only for a request that leaves the machine; see internal/session.
package egress

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// The kinds of request a line records.
const (
	// KindChat is one question sent to the chat model.
	KindChat = "chat"
	// KindRerank is one re-ranking call sent to the chat model.
	KindRerank = "rerank"
	// KindEmbed is one batch of texts sent to the embedding model: passages
	// while indexing, or the retrieval query of a question.
	KindEmbed = "embed"
)

// File names in the state directory.
const (
	FileName     = "egress.log"
	PreviousName = "egress.log.1"
	LockName     = "egress.lock"
)

// MaxBytes is the size at which the log is rotated. The current file never
// grows past it: a line that would take it past is written to a new file
// after the current one is renamed to PreviousName.
const MaxBytes = 1 << 20

// maxFieldBytes bounds the configuration values a line carries, so one line
// stays small whatever the configuration holds, and the reader can bound
// what it reads.
const maxFieldBytes = 256

// maxLineBytes is more than any line the writer produces: four bounded
// fields, each of which JSON can at most sextuple, the hash, the time, and
// the numbers. The reader treats a longer line as damaged.
const maxLineBytes = 8 << 10

// lockWait bounds how long a write waits for another process that is writing
// the log. A write that cannot take the lock in time is dropped.
var lockWait = 250 * time.Millisecond

// Entry is one line of the log.
type Entry struct {
	Time      time.Time `json:"time"`
	Workspace string    `json:"workspace"`
	Endpoint  string    `json:"endpoint"`
	Model     string    `json:"model"`
	Kind      string    `json:"kind"`
	// Passages is the number of sources of a chat request, of candidates of
	// a re-ranking call, or of texts in an embedding batch.
	Passages int `json:"passages"`
	// Tokens is the estimated size of the prompt or of the texts.
	Tokens int `json:"tokens"`
	// Question is the SHA-256 of the cleaned question, in hex, and empty for
	// an embedding batch.
	Question string `json:"question_sha256,omitempty"`
}

// Recorder records one request that is about to leave the machine. question
// is the cleaned question the request carries, or "" for none; only its hash
// is kept. A Recorder never fails and never blocks for long.
type Recorder interface {
	Record(kind, model string, passages, tokens int, question string)
}

// HashQuestion is the hash a line carries for question.
func HashQuestion(question string) string {
	if question == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(question))
	return hex.EncodeToString(sum[:])
}

// Log is the egress log of one state directory, for the requests of one
// workspace. A nil *Log records nothing.
type Log struct {
	dir       string
	workspace string
	maxBytes  int64
	now       func() time.Time
	// mu serializes the writes of this process. The lock file serializes
	// them with other processes where there is an advisory lock.
	mu sync.Mutex
	// failed counts the lines that could not be written, for tests.
	failed int
}

// New returns the log in the state directory dir for requests made from
// workspace, which is "" when the folder is not a workspace. It touches
// nothing on disk. It is nil when dir is empty: there is then nowhere to
// keep a record, and every record is a no-op.
func New(dir, workspace string) *Log {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	return &Log{dir: dir, workspace: workspace, maxBytes: MaxBytes, now: time.Now}
}

// Path is the log file in the state directory dir.
func Path(dir string) string { return filepath.Join(dir, FileName) }

// View is a Recorder for the requests sent to one endpoint. A nil *View
// records nothing.
type View struct {
	log      *Log
	endpoint string
}

// View returns the recorder for requests sent to endpoint. It is nil when
// the log is nil.
func (l *Log) View(endpoint string) *View {
	if l == nil {
		return nil
	}
	return &View{log: l, endpoint: endpoint}
}

// Record appends one line. See Recorder.
func (v *View) Record(kind, model string, passages, tokens int, question string) {
	if v == nil || v.log == nil {
		return
	}
	l := v.log
	_ = l.append(Entry{
		Time:      l.now().UTC().Truncate(time.Second),
		Workspace: bound(l.workspace),
		Endpoint:  bound(v.endpoint),
		Model:     bound(model),
		Kind:      kind,
		Passages:  max(passages, 0),
		Tokens:    max(tokens, 0),
		Question:  HashQuestion(question),
	})
}

// bound cuts a configuration value to maxFieldBytes on a rune boundary.
func bound(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if len(s) <= maxFieldBytes {
		return s
	}
	s = s[:maxFieldBytes]
	// Only the last rune can have been cut.
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// errNotRegular refuses a log path that is not a regular file.
var errNotRegular = errors.New("the egress log is not a regular file with one name")

// append writes e as one line. Every failure is returned for the tests and
// dropped by Record.
func (l *Log) append(e Entry) (err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	defer func() {
		if err != nil {
			l.failed++
		}
	}()
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if len(line) > maxLineBytes {
		return errors.New("the egress line is too long")
	}
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return err
	}
	unlock, err := lockFile(filepath.Join(l.dir, LockName), lockWait)
	if err != nil {
		return err
	}
	defer unlock()

	path := Path(l.dir)
	f, err := openForAppend(path)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	if info.Size() > 0 && info.Size()+int64(len(line)) > l.maxBytes {
		// The rotation happens under the lock, so no other process appends
		// to the file that is renamed. A rotation that fails drops the
		// line: the cap holds before the record does.
		f.Close()
		if err := os.Rename(path, filepath.Join(l.dir, PreviousName)); err != nil {
			return fmt.Errorf("rotate the egress log: %w", err)
		}
		if f, err = openForAppend(path); err != nil {
			return err
		}
	}
	// One write of the whole line, with O_APPEND, so a reader never sees a
	// line of this writer interleaved with another.
	_, err = f.Write(line)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// openForAppend opens the log for appending, creating it mode 0600. A
// symbolic link, a named pipe, or anything else that is not a regular file is
// refused without being written. The mode is set again on every open, so a
// file that existed with a wider mode is made private.
func openForAppend(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|openFlags, 0o600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil && (!info.Mode().IsRegular() || !singleLink(info)) {
		err = errNotRegular
	}
	if err == nil {
		err = f.Chmod(0o600)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// isNotExist reports a missing file.
func isNotExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }
