package llm

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"
)

// readLine reads one line without its line ending. A line longer than
// maxLineBytes is an error, so a backend cannot make the client buffer
// without bound. At end of input it returns the final partial line together
// with io.EOF.
func readLine(r *bufio.Reader) (string, error) {
	var b strings.Builder
	for {
		part, err := r.ReadSlice('\n')
		if b.Len()+len(part) > maxLineBytes {
			return "", errors.New("the backend sent a line longer than the size limit")
		}
		b.Write(part)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return strings.TrimRight(b.String(), "\r\n"), err
	}
}

// streamEnd maps the error that ended a stream. A cancelled context is
// reported as such; a clean end of input before the backend said it was done
// is accepted, because the text delivered so far is all there is.
func streamEnd(ctx context.Context, err error) error {
	if errors.Is(err, ErrAnswerTooLong) || errors.Is(err, ErrBackendStalled) {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, io.EOF) {
		return nil
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return errors.New("the connection closed in the middle of the answer")
	}
	return cleanNetError(err)
}

// readSSE parses a server-sent event stream and calls fn with the data of
// each event. Events may arrive split at any byte: lines are assembled before
// they are interpreted, and an event is dispatched at its blank line. fn
// returns done to stop reading.
func readSSE(body io.Reader, fn func(data string) (done bool, err error)) error {
	r := bufio.NewReaderSize(body, 64<<10)
	var data []string
	size := 0
	dispatch := func() (bool, error) {
		if len(data) == 0 {
			return false, nil
		}
		payload := strings.Join(data, "\n")
		data, size = data[:0], 0
		return fn(payload)
	}
	for {
		line, err := readLine(r)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		switch {
		case line == "":
			if done, ferr := dispatch(); ferr != nil || done {
				return ferr
			}
		case strings.HasPrefix(line, ":"):
			// comment, used as a keep-alive
		case strings.HasPrefix(line, "data:"):
			value := strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " ")
			size += len(value)
			if size > maxLineBytes {
				return errors.New("the backend sent an event larger than the size limit")
			}
			data = append(data, value)
		}
		if errors.Is(err, io.EOF) {
			// A final event without its blank line is still an event.
			if _, ferr := dispatch(); ferr != nil {
				return ferr
			}
			return io.EOF
		}
	}
}
