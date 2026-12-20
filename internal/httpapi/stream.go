package httpapi

import (
	"bytes"
	"net/http"
	"time"
)

// stream writes server-sent events. It starts with its first event: until
// then nothing is written, so the caller can still answer with a document.
type stream struct {
	w       http.ResponseWriter
	started bool
	// failed is the first write error. The caller went away, or stopped
	// reading; nothing more is written.
	failed error
	// onFail, when set, is called once when a write fails, so what is being
	// streamed can be stopped.
	onFail func()
}

func newStream(w http.ResponseWriter) *stream { return &stream{w: w} }

func (s *stream) fail(err error) {
	if s.failed != nil {
		return
	}
	s.failed = err
	if s.onFail != nil {
		s.onFail()
	}
}

// start sends the header of the stream.
func (s *stream) start() {
	if s.started {
		return
	}
	s.started = true
	h := s.w.Header()
	h.Set("Content-Type", "text/event-stream")
	// A proxy on the way must pass each event on as it comes.
	h.Set("X-Accel-Buffering", "no")
	s.w.WriteHeader(http.StatusOK)
	s.flush()
}

func (s *stream) flush() {
	rc := http.NewResponseController(s.w)
	rc.SetWriteDeadline(time.Now().Add(writeTimeout))
	if err := rc.Flush(); err != nil {
		s.fail(err)
	}
	rc.SetWriteDeadline(time.Time{})
}

// event sends one event: its name and its data, which is one JSON document
// on one line. The encoder writes a line break inside a string as an escape,
// so the data never ends an event early.
func (s *stream) event(name string, data any) error {
	if s.failed != nil {
		return s.failed
	}
	doc, err := encode(data)
	if err != nil {
		return err
	}
	s.start()
	var b bytes.Buffer
	b.WriteString("event: " + name + "\ndata: ")
	b.Write(bytes.TrimRight(doc, "\n"))
	b.WriteString("\n\n")
	if err := write(s.w, b.Bytes()); err != nil {
		s.fail(err)
		return err
	}
	s.flush()
	return s.failed
}
