package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-message/charset"
)

// GmailAddress is the IMAP server of Gmail. It is not a setting: the app
// password is only ever sent to this host, over TLS with a verified
// certificate.
const GmailAddress = "imap.gmail.com:993"

// GmailAllMail is the English name of All Mail, used when no mailbox carries
// the \All special-use attribute.
const GmailAllMail = "[Gmail]/All Mail"

// Network timeouts. A server that stops answering ends the run instead of
// holding it for ever, and one that answers slowly on purpose is stopped by
// the deadline of each command.
const (
	dialTimeout = 30 * time.Second
	ioTimeout   = 2 * time.Minute
	// Each command must finish within its deadline. A part is the largest
	// answer: 88 MiB in half an hour is 50 KB/s.
	openTimeout   = 2 * time.Minute
	searchTimeout = 10 * time.Minute
	metaTimeout   = 10 * time.Minute
	partTimeout   = 30 * time.Minute
	// maxMailboxes bounds the LIST answer that is read.
	maxMailboxes = 10_000
)

// IMAPOptions configure an IMAP source.
type IMAPOptions struct {
	// Address is host:port; empty means GmailAddress.
	Address string
	// Username and Password are the account and its app password.
	Username, Password string
	// TLSConfig overrides the TLS settings; tests use it to trust a local
	// certificate. Nil means the system roots and the host's name.
	TLSConfig *tls.Config
	// Insecure connects without TLS. It exists for tests against a local
	// server only.
	Insecure bool
}

// IMAP is a Source over IMAP4rev1.
type IMAP struct {
	opts   IMAPOptions
	mu     sync.Mutex
	conn   *guardConn
	client *imapclient.Client
	box    Mailbox
}

// NewIMAP returns a source that connects when it is opened.
func NewIMAP(opts IMAPOptions) *IMAP {
	if opts.Address == "" {
		opts.Address = GmailAddress
	}
	return &IMAP{opts: opts}
}

func (s *IMAP) dial(ctx context.Context) (net.Conn, error) {
	d := &net.Dialer{Timeout: dialTimeout}
	raw, err := d.DialContext(ctx, "tcp", s.opts.Address)
	if err != nil {
		return nil, err
	}
	if s.opts.Insecure {
		return raw, nil
	}
	cfg := s.opts.TLSConfig
	if cfg == nil {
		host, _, err := net.SplitHostPort(s.opts.Address)
		if err != nil {
			raw.Close()
			return nil, err
		}
		cfg = &tls.Config{ServerName: host}
	} else {
		cfg = cfg.Clone()
	}
	if cfg.MinVersion < tls.VersionTLS12 {
		cfg.MinVersion = tls.VersionTLS12
	}
	conn := tls.Client(raw, cfg)
	hctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	if err := conn.HandshakeContext(hctx); err != nil {
		raw.Close()
		return nil, err
	}
	return conn, nil
}

// command bounds one command: the connection is closed when ctx ends or the
// command's deadline passes, so a blocked command returns. The returned
// function releases the bound.
func (s *IMAP) command(ctx context.Context, limit time.Duration) (context.Context, func()) {
	c := s.client
	cctx, cancel := context.WithTimeout(ctx, limit)
	stop := context.AfterFunc(cctx, func() { c.Close() })
	return cctx, func() { stop(); cancel() }
}

// fail turns an error from the client into one of the package's errors. The
// password never appears in it. ctx is the caller's context and cctx the
// command's.
func (s *IMAP) fail(ctx, cctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if s.conn != nil {
		if v := s.conn.violation(); v != nil {
			return v
		}
	}
	if cctx.Err() != nil {
		return &NetworkError{Err: errors.New("the server did not finish answering in time")}
	}
	var pe *ProtocolError
	if errors.As(err, &pe) {
		return err
	}
	var re *ResponseError
	if errors.As(err, &re) {
		return err
	}
	var ie *imap.Error
	if errors.As(err, &ie) {
		return &ProtocolError{Text: redact(ie.Error(), s.opts.Password)}
	}
	if isResponseParseError(err) {
		return &ResponseError{Text: redact(err.Error(), s.opts.Password)}
	}
	return &NetworkError{Err: errors.New(redact(err.Error(), s.opts.Password))}
}

// isResponseParseError says the IMAP library could not parse the server's
// answer. The library does not export its decoder error type, so its text is
// the signal: the decoder prefixes "imapwire:", and the client prefixes the
// response part with "in response-data:".
func isResponseParseError(err error) bool {
	text := err.Error()
	return strings.Contains(text, "imapwire:") || strings.Contains(text, "in response-data:")
}

// redact removes the password from text, in case a server or library echoes
// it.
func redact(text, password string) string {
	if strings.TrimSpace(password) == "" {
		return text
	}
	text = strings.ReplaceAll(text, password, "[password]")
	if compact := strings.ReplaceAll(password, " ", ""); len(compact) >= 4 {
		text = strings.ReplaceAll(text, compact, "[password]")
	}
	return text
}

// Open connects, logs in, finds All Mail, and examines it.
func (s *IMAP) Open(ctx context.Context) (Mailbox, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.openLocked(ctx)
}

// openLocked is Open with the lock held.
func (s *IMAP) openLocked(ctx context.Context) (Mailbox, error) {
	if s.client != nil {
		return s.box, nil
	}
	conn, err := s.dial(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return Mailbox{}, ctx.Err()
		}
		return Mailbox{}, &NetworkError{Err: err}
	}
	s.conn = &guardConn{Conn: conn}
	s.client = imapclient.New(s.conn, &imapclient.Options{
		WordDecoder: &mime.WordDecoder{CharsetReader: charset.Reader},
	})
	cctx, release := s.command(ctx, openTimeout)
	defer release()
	box, err := s.open(ctx, cctx)
	if err != nil {
		s.client.Close()
		s.client, s.conn = nil, nil
		return Mailbox{}, err
	}
	s.box = box
	return box, nil
}

// reopen replaces a client whose decoder is in an error state, so a retry
// starts on a clean connection.
func (s *IMAP) reopen(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil {
		s.client.Close()
		s.client, s.conn = nil, nil
	}
	_, err := s.openLocked(ctx)
	return err
}

func (s *IMAP) open(ctx, cctx context.Context) (Mailbox, error) {
	if err := s.client.WaitGreeting(); err != nil {
		return Mailbox{}, s.fail(ctx, cctx, err)
	}
	if err := s.client.Login(s.opts.Username, s.opts.Password).Wait(); err != nil {
		var ie *imap.Error
		if ctx.Err() == nil && cctx.Err() == nil && errors.As(err, &ie) {
			return Mailbox{}, &AuthError{Text: redact(strings.TrimSpace(ie.Text), s.opts.Password)}
		}
		return Mailbox{}, s.fail(ctx, cctx, err)
	}
	name, err := s.findAllMail(ctx, cctx)
	if err != nil {
		return Mailbox{}, err
	}
	data, err := s.client.Select(name, &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		return Mailbox{}, s.fail(ctx, cctx, err)
	}
	if data.UIDValidity == 0 {
		return Mailbox{}, &ProtocolError{Text: "the mailbox has no UIDVALIDITY"}
	}
	return Mailbox{Name: name, UIDValidity: data.UIDValidity}, nil
}

// findAllMail lists the mailboxes and picks the one marked \All, or
// [Gmail]/All Mail when none is marked. A mailbox that cannot be selected,
// or that is also marked as junk or trash, is never picked.
func (s *IMAP) findAllMail(ctx, cctx context.Context) (string, error) {
	var opts *imap.ListOptions
	if s.client.Caps().Has(imap.CapSpecialUse) {
		opts = &imap.ListOptions{ReturnSpecialUse: true}
	}
	cmd := s.client.List("", "*", opts)
	marked, named := "", false
	for n := 0; ; n++ {
		data := cmd.Next()
		if data == nil {
			break
		}
		if n >= maxMailboxes {
			cmd.Close()
			return "", &ProtocolError{Text: "the server lists too many mailboxes"}
		}
		if has(data.Attrs, imap.MailboxAttrNoSelect) || has(data.Attrs, imap.MailboxAttrNonExistent) ||
			has(data.Attrs, imap.MailboxAttrJunk) || has(data.Attrs, imap.MailboxAttrTrash) {
			continue
		}
		if has(data.Attrs, imap.MailboxAttrAll) && marked == "" {
			marked = data.Mailbox
		}
		if data.Mailbox == GmailAllMail {
			named = true
		}
	}
	if err := cmd.Close(); err != nil {
		return "", s.fail(ctx, cctx, err)
	}
	switch {
	case marked != "":
		return marked, nil
	case named:
		return GmailAllMail, nil
	}
	return "", ErrNoAllMail
}

func has(attrs []imap.MailboxAttr, want imap.MailboxAttr) bool {
	for _, a := range attrs {
		if strings.EqualFold(string(a), string(want)) {
			return true
		}
	}
	return false
}

func (s *IMAP) opened() (*imapclient.Client, error) {
	if s.client == nil {
		return nil, errors.New("the mailbox is not open")
	}
	return s.client, nil
}

// UIDs searches for every message. The answer must agree with the number
// of messages the server reports for the mailbox: a sync removes the files
// of every recorded message missing from it, so an answer that is empty or
// short by mistake must not pass for a mailbox that was emptied.
func (s *IMAP) UIDs(ctx context.Context) ([]uint32, error) {
	return s.search(ctx, &imap.SearchCriteria{}, true)
}

// UIDsSince searches for the messages received on day or later.
func (s *IMAP) UIDsSince(ctx context.Context, day time.Time) ([]uint32, error) {
	return s.search(ctx, &imap.SearchCriteria{Since: day}, false)
}

func (s *IMAP) search(ctx context.Context, criteria *imap.SearchCriteria, all bool) ([]uint32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.opened()
	if err != nil {
		return nil, err
	}
	cctx, release := s.command(ctx, searchTimeout)
	defer release()
	data, err := c.UIDSearch(criteria, nil).Wait()
	if err != nil {
		return nil, s.fail(ctx, cctx, err)
	}
	var set imap.UIDSet
	switch v := data.All.(type) {
	case imap.UIDSet:
		set = v
	case nil:
	default:
		// A sequence-number answer to a UID search, as a server that
		// leaves the UID marker out of an ESEARCH reply sends.
		return nil, &ProtocolError{Text: "the server answered a UID search with message sequence numbers"}
	}
	uids, err := expandUIDs(set, MaxUIDs)
	if err != nil {
		return nil, err
	}
	if all {
		if box := c.Mailbox(); box != nil && !countAgrees(len(uids), box.NumMessages) {
			return nil, &ProtocolError{Text: fmt.Sprintf("the server reports %d messages in the mailbox, and its search found %d",
				box.NumMessages, len(uids))}
		}
	}
	return uids, nil
}

// countAgrees says a search for every message found about as many as the
// mailbox holds. Mail that arrives or is deleted between the two answers
// makes a small difference; nothing found in a mailbox that is not empty,
// or less than nine in ten of its messages, is an answer that cannot be
// trusted.
func countAgrees(found int, exists uint32) bool {
	if exists == 0 {
		return true
	}
	if found == 0 {
		return false
	}
	return uint64(found)*10 >= uint64(exists)*9
}

// expandUIDs lists the UIDs of set, ascending and without repeats. It
// refuses a set with an open end or more than limit members before it
// allocates them, so a server cannot make it hold billions of numbers.
func expandUIDs(set imap.UIDSet, limit int) ([]uint32, error) {
	total := 0
	for _, r := range set {
		start, stop := uint32(r.Start), uint32(r.Stop)
		if start == 0 || stop == 0 {
			return nil, &ProtocolError{Text: "the server answered with an open-ended range of messages"}
		}
		if start > stop {
			start, stop = stop, start
		}
		n := int64(stop) - int64(start) + 1
		if n > int64(limit) || total+int(n) > limit {
			return nil, &ProtocolError{Text: fmt.Sprintf("the server answered with more than %d messages", limit)}
		}
		total += int(n)
	}
	out := make([]uint32, 0, total)
	for _, r := range set {
		start, stop := uint32(r.Start), uint32(r.Stop)
		if start > stop {
			start, stop = stop, start
		}
		for u := start; ; u++ {
			out = append(out, u)
			if u == stop {
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return dedupe(out), nil
}

func dedupe(sorted []uint32) []uint32 {
	if len(sorted) < 2 {
		return sorted
	}
	out := sorted[:1]
	for _, u := range sorted[1:] {
		if u != out[len(out)-1] {
			out = append(out, u)
		}
	}
	return out
}

// Meta fetches the UID, received date, structure, and header of uids. Bodies
// are not fetched, and BODY.PEEK leaves every message unread.
func (s *IMAP) Meta(ctx context.Context, uids []uint32) ([]Meta, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	s.mu.Lock()
	metas, err := s.metaLocked(ctx, uids)
	s.mu.Unlock()
	if err == nil {
		return metas, nil
	}
	var re *ResponseError
	if !errors.As(err, &re) {
		return nil, err
	}
	// A parse error leaves the client's decoder in an error state. Open a
	// clean connection, then retry in smaller pieces so one message the
	// library cannot read does not stop the batch.
	if rerr := s.reopen(ctx); rerr != nil {
		return nil, rerr
	}
	if len(uids) == 1 {
		return []Meta{{UID: uids[0], Err: err}}, nil
	}
	mid := len(uids) / 2
	left, lerr := s.Meta(ctx, uids[:mid])
	if lerr != nil {
		return nil, lerr
	}
	right, rerr := s.Meta(ctx, uids[mid:])
	if rerr != nil {
		return nil, rerr
	}
	return append(left, right...), nil
}

// metaLocked reads the structures of uids with the lock held.
func (s *IMAP) metaLocked(ctx context.Context, uids []uint32) ([]Meta, error) {
	c, err := s.opened()
	if err != nil {
		return nil, err
	}
	cctx, release := s.command(ctx, metaTimeout)
	defer release()
	want := make(map[uint32]bool, len(uids))
	set := imap.UIDSet{}
	for _, u := range uids {
		want[u] = true
		set.AddNum(imap.UID(u))
	}
	header := &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader, Peek: true,
		Partial: &imap.SectionPartial{Offset: 0, Size: MaxHeaderBytes}}
	cmd := c.Fetch(set, &imap.FetchOptions{
		UID:           true,
		InternalDate:  true,
		BodyStructure: &imap.FetchItemBodyStructure{Extended: true},
		BodySection:   []*imap.FetchItemBodySection{header},
	})
	var out []Meta
	for {
		msg := cmd.Next()
		if msg == nil {
			break
		}
		m, err := readMeta(msg)
		if err != nil {
			cmd.Close()
			return nil, s.fail(ctx, cctx, err)
		}
		if m.UID == 0 || !want[m.UID] {
			continue // an answer about a message that was not asked for
		}
		delete(want, m.UID)
		out = append(out, m)
	}
	if err := cmd.Close(); err != nil {
		return nil, s.fail(ctx, cctx, err)
	}
	return out, nil
}

func readMeta(msg *imapclient.FetchMessageData) (Meta, error) {
	var m Meta
	sawStructure := false
	for {
		item := msg.Next()
		if item == nil {
			break
		}
		switch it := item.(type) {
		case imapclient.FetchItemDataUID:
			m.UID = uint32(it.UID)
		case imapclient.FetchItemDataInternalDate:
			m.InternalDate = it.Time
		case imapclient.FetchItemDataBodyStructure:
			sawStructure = true
			if it.BodyStructure == nil {
				m.Err = errors.New("the server sent no message structure")
				continue
			}
			parts, err := flatten(it.BodyStructure)
			m.Parts, m.Err = parts, err
		case imapclient.FetchItemDataBodySection:
			if it.Literal == nil {
				continue
			}
			data, _, err := readLiteral(it.Literal, MaxHeaderBytes)
			if err != nil {
				return m, err
			}
			m.Header = data
		}
	}
	if !sawStructure && m.Err == nil {
		m.Err = errors.New("the server sent no message structure")
	}
	return m, nil
}

// readLiteral reads at most limit bytes of r. A literal the server declares
// far larger than was asked for is refused before it is read.
func readLiteral(r imap.LiteralReader, limit int64) ([]byte, bool, error) {
	if r.Size() > limit+1 {
		return nil, false, &ProtocolError{Text: fmt.Sprintf("the server sent %d bytes where at most %d were asked for", r.Size(), limit+1)}
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > limit {
		return data[:limit], false, nil
	}
	return data, true, nil
}

// flatten lists the leaves of a structure with their IMAP part numbers. A
// message/rfc822 part is a leaf: a forwarded message is not opened.
func flatten(bs imap.BodyStructure) ([]Part, error) {
	var out []Part
	var walk func(bs imap.BodyStructure, path []int, depth int) error
	walk = func(bs imap.BodyStructure, path []int, depth int) error {
		if depth > maxDepth {
			return errors.New("the message structure is nested too deeply")
		}
		switch b := bs.(type) {
		case *imap.BodyStructureMultiPart:
			for i, child := range b.Children {
				p := append(append([]int(nil), path...), i+1)
				if err := walk(child, p, depth+1); err != nil {
					return err
				}
			}
		case *imap.BodyStructureSinglePart:
			if len(path) == 0 {
				path = []int{1}
			}
			part := Part{
				Section:  path,
				Type:     b.MediaType(),
				Params:   lowerKeys(b.Params),
				Encoding: strings.ToLower(b.Encoding),
				Filename: b.Filename(),
				Size:     int64(b.Size),
			}
			if d := b.Disposition(); d != nil {
				part.Disposition = strings.ToLower(d.Value)
			}
			out = append(out, part)
			if len(out) > maxStructureParts {
				return errors.New("the message structure has more parts than the limit")
			}
		default:
			return errors.New("the message structure cannot be read")
		}
		return nil
	}
	if err := walk(bs, nil, 0); err != nil {
		return nil, err
	}
	return out, nil
}

func lowerKeys(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[strings.ToLower(k)] = v
	}
	return out
}

// Part fetches one part with BODY.PEEK, at most limit bytes of it.
func (s *IMAP) Part(ctx context.Context, uid uint32, section []int, limit int64) ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.opened()
	if err != nil {
		return nil, false, err
	}
	cctx, release := s.command(ctx, partTimeout)
	defer release()
	item := &imap.FetchItemBodySection{Part: section, Peek: true,
		Partial: &imap.SectionPartial{Offset: 0, Size: limit + 1}}
	cmd := c.Fetch(imap.UIDSetNum(imap.UID(uid)), &imap.FetchOptions{
		UID:         true,
		BodySection: []*imap.FetchItemBodySection{item},
	})
	var (
		data     []byte
		complete bool
		found    bool
	)
	for {
		msg := cmd.Next()
		if msg == nil {
			break
		}
		for {
			it := msg.Next()
			if it == nil {
				break
			}
			body, ok := it.(imapclient.FetchItemDataBodySection)
			if !ok || body.Literal == nil || found {
				continue
			}
			d, c, err := readLiteral(body.Literal, limit)
			if err != nil {
				cmd.Close()
				return nil, false, s.fail(ctx, cctx, err)
			}
			data, complete, found = d, c, true
		}
	}
	if err := cmd.Close(); err != nil {
		return nil, false, s.fail(ctx, cctx, err)
	}
	if !found {
		return nil, false, &ProtocolError{Text: fmt.Sprintf("the server sent no part %s of message %d", sectionName(section), uid)}
	}
	return data, complete, nil
}

func sectionName(section []int) string {
	parts := make([]string, len(section))
	for i, n := range section {
		parts[i] = fmt.Sprint(n)
	}
	return strings.Join(parts, ".")
}

// Close logs out and ends the connection.
func (s *IMAP) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client == nil {
		return nil
	}
	c := s.client
	s.client, s.conn = nil, nil
	done := make(chan struct{})
	go func() {
		c.Logout().Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
	return c.Close()
}
