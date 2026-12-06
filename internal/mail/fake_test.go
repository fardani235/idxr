package mail

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"mime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-message/textproto"
)

// fakeMessage is one message in a fake mailbox, kept as the raw RFC 5322
// text a server would hold.
type fakeMessage struct {
	raw      string
	received time.Time
	// broken makes the structure unreadable, as a server can.
	broken bool
}

// fakeSource is a mailbox in memory. It serves the same encoded parts an
// IMAP server would, so the decoding is tested from real MIME text, and it
// records what was fetched.
type fakeSource struct {
	t           *testing.T
	mu          sync.Mutex
	name        string
	uidValidity uint32
	messages    map[uint32]*fakeMessage

	openErr error
	// partErr, when set, is returned by Part; failAfter counts the Part
	// calls that succeed first.
	partErr   error
	failAfter int
	// cancel is called after cancelAfter successful Part calls.
	cancel      func()
	cancelAfter int

	opened    int
	metaCalls [][]uint32
	// metaErr makes Meta fail for a batch that contains one of these UIDs,
	// as the server's answer for the whole FETCH does.
	metaErr    map[uint32]error
	partCalls  []string // "<uid>:<section>"
	sinceCalls []time.Time
}

func newFake(t *testing.T) *fakeSource {
	return &fakeSource{t: t, name: "[Gmail]/All Mail", uidValidity: 7, messages: map[uint32]*fakeMessage{}}
}

func (f *fakeSource) add(uid uint32, raw string, received time.Time) {
	f.messages[uid] = &fakeMessage{raw: strings.ReplaceAll(raw, "\n", "\r\n"), received: received}
}

func (f *fakeSource) Open(ctx context.Context) (Mailbox, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.openErr != nil {
		return Mailbox{}, f.openErr
	}
	f.opened++
	return Mailbox{Name: f.name, UIDValidity: f.uidValidity}, ctx.Err()
}

func (f *fakeSource) UIDs(ctx context.Context) ([]uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []uint32
	for u := range f.messages {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, ctx.Err()
}

func (f *fakeSource) UIDsSince(ctx context.Context, day time.Time) ([]uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sinceCalls = append(f.sinceCalls, day)
	var out []uint32
	for u, m := range f.messages {
		y, mo, d := m.received.UTC().Date()
		if !time.Date(y, mo, d, 0, 0, 0, 0, time.UTC).Before(day) {
			out = append(out, u)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, ctx.Err()
}

func (f *fakeSource) Meta(ctx context.Context, uids []uint32) ([]Meta, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.metaCalls = append(f.metaCalls, append([]uint32(nil), uids...))
	for _, u := range uids {
		if err := f.metaErr[u]; err != nil {
			return nil, err
		}
	}
	var out []Meta
	for _, u := range uids {
		m, ok := f.messages[u]
		if !ok {
			continue
		}
		header, parts, _, err := parseRaw([]byte(m.raw))
		meta := Meta{UID: u, InternalDate: m.received, Header: header, Parts: parts}
		if err != nil || m.broken {
			meta.Parts, meta.Err = nil, fmt.Errorf("the structure cannot be read")
		}
		out = append(out, meta)
	}
	return out, nil
}

func (f *fakeSource) Part(ctx context.Context, uid uint32, section []int, limit int64) ([]byte, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if f.partErr != nil {
		if f.failAfter == 0 {
			return nil, false, f.partErr
		}
		f.failAfter--
	}
	f.partCalls = append(f.partCalls, fmt.Sprintf("%d:%s", uid, sectionName(section)))
	if f.cancel != nil {
		f.cancelAfter--
		if f.cancelAfter == 0 {
			f.cancel()
		}
	}
	m, ok := f.messages[uid]
	if !ok {
		return nil, false, &ProtocolError{Text: "no such message"}
	}
	_, _, bodies, err := parseRaw([]byte(m.raw))
	if err != nil {
		return nil, false, err
	}
	data, ok := bodies[sectionName(section)]
	if !ok {
		return nil, false, &ProtocolError{Text: "no such part"}
	}
	if int64(len(data)) > limit {
		return data[:limit], false, nil
	}
	return data, true, nil
}

func (f *fakeSource) Close() error { return nil }

// parseRaw splits a raw message into its header block, its leaves with IMAP
// part numbers, and each leaf's encoded body, as a server would.
func parseRaw(raw []byte) (header []byte, parts []Part, bodies map[string][]byte, err error) {
	end := bytes.Index(raw, []byte("\r\n\r\n"))
	if end < 0 {
		return nil, nil, nil, fmt.Errorf("no end of header")
	}
	header = raw[:end+4]
	h, err := textproto.ReadHeader(bufio.NewReader(bytes.NewReader(header)))
	if err != nil {
		return nil, nil, nil, err
	}
	bodies = map[string][]byte{}
	var walk func(h textproto.Header, body io.Reader, path []int) error
	walk = func(h textproto.Header, body io.Reader, path []int) error {
		mt, params, err := mime.ParseMediaType(h.Get("Content-Type"))
		if err != nil {
			mt, params = "text/plain", map[string]string{"charset": "us-ascii"}
		}
		if strings.HasPrefix(mt, "multipart/") {
			mr := textproto.NewMultipartReader(body, params["boundary"])
			for i := 1; ; i++ {
				p, err := mr.NextPart()
				if err == io.EOF {
					return nil
				}
				if err != nil {
					return err
				}
				if err := walk(p.Header, p, append(append([]int(nil), path...), i)); err != nil {
					return err
				}
			}
		}
		if len(path) == 0 {
			path = []int{1}
		}
		data, err := io.ReadAll(body)
		if err != nil {
			return err
		}
		part := Part{Section: path, Type: mt, Params: params, Encoding: strings.ToLower(h.Get("Content-Transfer-Encoding")),
			Size: int64(len(data))}
		if d, dp, err := mime.ParseMediaType(h.Get("Content-Disposition")); err == nil {
			part.Disposition, part.Filename = d, dp["filename"]
		}
		if part.Filename == "" {
			part.Filename = params["name"]
		}
		parts = append(parts, part)
		bodies[sectionName(path)] = data
		return nil
	}
	err = walk(h, bytes.NewReader(raw[end+4:]), nil)
	return header, parts, bodies, err
}
