package httpapi

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// failing is a response whose writes fail after the first n, as the writes
// to a caller that stopped reading do once their deadline passes.
type failing struct {
	*httptest.ResponseRecorder
	left int
}

func (f *failing) Write(p []byte) (int, error) {
	if f.left <= 0 {
		return 0, errors.New("i/o timeout")
	}
	f.left--
	return f.ResponseRecorder.Write(p)
}

// A stream starts with its first event, writes one JSON document per event
// on one line, and stops for good when a write fails, telling its owner.
func TestStream(t *testing.T) {
	rec := httptest.NewRecorder()
	s := newStream(rec)
	if s.started || rec.Body.Len() != 0 {
		t.Fatal("a stream wrote before its first event")
	}
	if err := s.event("token", map[string]string{"text": "a\nb c </script>"}); err != nil {
		t.Fatal(err)
	}
	if err := s.event("done", map[string]any{"outcome": "answered"}); err != nil {
		t.Fatal(err)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/event-stream" || rec.Code != http.StatusOK {
		t.Fatalf("header %q, status %d", got, rec.Code)
	}
	body := rec.Body.String()
	events := strings.Split(strings.TrimSuffix(body, "\n\n"), "\n\n")
	if len(events) != 2 || !strings.HasPrefix(events[0], "event: token\ndata: {") || !strings.HasPrefix(events[1], "event: done\ndata: {") {
		t.Fatalf("events: %q", body)
	}
	// A line break inside a string cannot end an event early: each event is
	// its name line and one data line.
	for _, e := range events {
		if strings.Count(e, "\n") != 1 || strings.ContainsRune(e, ' ') {
			t.Fatalf("an event of more than two lines: %q", e)
		}
	}

	// A write that fails ends the stream: the owner is told once, and
	// nothing more is written.
	fw := &failing{ResponseRecorder: httptest.NewRecorder(), left: 1}
	told := 0
	s = newStream(fw)
	s.onFail = func() { told++ }
	if err := s.event("token", map[string]string{"text": "one"}); err != nil {
		t.Fatalf("the first event: %v", err)
	}
	if err := s.event("token", map[string]string{"text": "two"}); err == nil {
		t.Fatal("a failed write was not reported")
	}
	before := fw.Body.Len()
	for i := 0; i < 3; i++ {
		if err := s.event("token", map[string]string{"text": "more"}); err == nil {
			t.Fatal("an event was written after a failure")
		}
	}
	if told != 1 || fw.Body.Len() != before || strings.Contains(fw.Body.String(), "two") {
		t.Fatalf("told %d times; body %q", told, fw.Body.String())
	}
}
