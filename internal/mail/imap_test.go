package mail

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
)

const (
	testUser     = "me@example.com"
	testPassword = "abcd efgh ijkl mnop"
)

// traffic records what the client sent, line by line.
type traffic struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (t *traffic) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.buf.Write(p)
}

func (t *traffic) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.buf.String()
}

// imapServer is an IMAP server in memory, over TLS with a certificate the
// test trusts.
type imapServer struct {
	addr    string
	user    *imapmemserver.User
	tls     *tls.Config
	traffic *traffic
}

func newIMAPServer(t *testing.T, mailboxes map[string][]imap.MailboxAttr) *imapServer {
	t.Helper()
	cert, pool := selfSigned(t)
	mem := imapmemserver.New()
	user := imapmemserver.NewUser(testUser, testPassword)
	mem.AddUser(user)
	for name, attrs := range mailboxes {
		if err := user.Create(name, &imap.CreateOptions{SpecialUse: attrs}); err != nil {
			t.Fatal(err)
		}
	}
	rec := &traffic{}
	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return &specialUseSession{Session: mem.NewSession(), boxes: mailboxes}, nil, nil
		},
		Caps: imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapSpecialUse: {}, imap.CapCreateSpecialUse: {}},
		// The traffic is recorded to check which commands the client sends.
		DebugWriter: rec,
		Logger:      discardLogger{},
	})
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return &imapServer{addr: ln.Addr().String(), user: user,
		tls: &tls.Config{RootCAs: pool, ServerName: "localhost"}, traffic: rec}
}

// specialUseSession lists the mailboxes with their special-use attributes,
// as Gmail does; the memory server does not keep them.
type specialUseSession struct {
	imapserver.Session
	boxes map[string][]imap.MailboxAttr
}

func (s *specialUseSession) List(w *imapserver.ListWriter, ref string, patterns []string, options *imap.ListOptions) error {
	var names []string
	for name := range s.boxes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		for _, pattern := range patterns {
			if imapserver.MatchList(name, '/', ref, pattern) {
				if err := w.WriteList(&imap.ListData{Mailbox: name, Delim: '/', Attrs: s.boxes[name]}); err != nil {
					return err
				}
				break
			}
		}
	}
	return nil
}

type discardLogger struct{}

func (discardLogger) Printf(string, ...any) {}

func selfSigned(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool
}

type literal struct{ *bytes.Reader }

func (l literal) Size() int64 { return int64(l.Reader.Len()) }

func (s *imapServer) append(t *testing.T, mailbox, raw string, at time.Time, flags ...imap.Flag) {
	t.Helper()
	data := strings.ReplaceAll(raw, "\n", "\r\n")
	if _, err := s.user.Append(mailbox, literal{bytes.NewReader([]byte(data))}, &imap.AppendOptions{Time: at, Flags: flags}); err != nil {
		t.Fatal(err)
	}
}

func (s *imapServer) source(password string) *IMAP {
	return NewIMAP(IMAPOptions{Address: s.addr, Username: testUser, Password: password, TLSConfig: s.tls})
}

func stringFlags(f []imap.Flag) []string {
	out := make([]string, len(f))
	for i, x := range f {
		out[i] = string(x)
	}
	return out
}

var gmailBoxes = map[string][]imap.MailboxAttr{
	"INBOX":             nil,
	"[Gmail]/All Mail":  {imap.MailboxAttrAll},
	"[Gmail]/Spam":      {imap.MailboxAttrJunk},
	"[Gmail]/Trash":     {imap.MailboxAttrTrash},
	"[Gmail]/Sent Mail": {imap.MailboxAttrSent},
}

func TestIMAPFindsAllMailBySpecialUse(t *testing.T) {
	srv := newIMAPServer(t, map[string][]imap.MailboxAttr{
		"INBOX": nil, "[Gmail]/Alle Nachrichten": {imap.MailboxAttrAll}, "[Gmail]/Papierkorb": {imap.MailboxAttrTrash},
	})
	src := srv.source(testPassword)
	defer src.Close()
	box, err := src.Open(context.Background())
	if err != nil || box.Name != "[Gmail]/Alle Nachrichten" || box.UIDValidity == 0 {
		t.Fatalf("%+v %v", box, err)
	}
	if !strings.Contains(srv.traffic.String(), "RETURN (SPECIAL-USE)") {
		t.Fatalf("no special-use list:\n%s", srv.traffic)
	}
}

func TestIMAPFallsBackToTheName(t *testing.T) {
	srv := newIMAPServer(t, map[string][]imap.MailboxAttr{"INBOX": nil, "[Gmail]/All Mail": nil})
	src := srv.source(testPassword)
	defer src.Close()
	box, err := src.Open(context.Background())
	if err != nil || box.Name != "[Gmail]/All Mail" {
		t.Fatalf("%+v %v", box, err)
	}
}

func TestIMAPWithoutAllMail(t *testing.T) {
	srv := newIMAPServer(t, map[string][]imap.MailboxAttr{"INBOX": nil, "Archive": {imap.MailboxAttrArchive}})
	src := srv.source(testPassword)
	defer src.Close()
	_, err := src.Open(context.Background())
	if !errors.Is(err, ErrNoAllMail) || !strings.Contains(err.Error(), "All Mail") {
		t.Fatalf("err %v", err)
	}
}

func TestIMAPAuthFailureNamesNoPassword(t *testing.T) {
	srv := newIMAPServer(t, gmailBoxes)
	const wrong = "wrong-secret-password"
	src := srv.source(wrong)
	defer src.Close()
	_, err := src.Open(context.Background())
	var ae *AuthError
	if !errors.As(err, &ae) {
		t.Fatalf("err %T %v", err, err)
	}
	if strings.Contains(err.Error(), wrong) {
		t.Fatalf("the error holds the password: %v", err)
	}
	if got := redact("server said "+testPassword+" and abcdefghijklmnop", testPassword); strings.Contains(got, "abcd") {
		t.Fatalf("not redacted: %q", got)
	}
}

func TestIMAPRefusesAnUntrustedCertificate(t *testing.T) {
	srv := newIMAPServer(t, gmailBoxes)
	src := NewIMAP(IMAPOptions{Address: srv.addr, Username: testUser, Password: testPassword})
	defer src.Close()
	_, err := src.Open(context.Background())
	var ne *NetworkError
	if !errors.As(err, &ne) {
		t.Fatalf("err %T %v", err, err)
	}
	if strings.Contains(srv.traffic.String(), "LOGIN") {
		t.Fatal("the password was sent to an untrusted server")
	}
}

func TestIMAPSearchStructureAndParts(t *testing.T) {
	srv := newIMAPServer(t, gmailBoxes)
	day := func(d int) time.Time { return time.Date(2025, 3, d, 12, 0, 0, 0, time.UTC) }
	srv.append(t, "[Gmail]/All Mail", plainMessage, day(1))
	srv.append(t, "[Gmail]/All Mail", strings.Replace(raw3(), "Subject: Contract", "Subject: Second", 1), day(5))
	srv.append(t, "[Gmail]/Spam", message(99, "spam"), day(5))

	src := srv.source(testPassword)
	defer src.Close()
	ctx := context.Background()
	if _, err := src.Open(ctx); err != nil {
		t.Fatal(err)
	}
	all, err := src.UIDs(ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("%v %v", all, err)
	}
	since, err := src.UIDsSince(ctx, day(3))
	if err != nil || len(since) != 1 || since[0] != all[1] {
		t.Fatalf("%v %v", since, err)
	}
	if !regexp.MustCompile(`UID SEARCH SINCE "?3-Mar-2025"?`).MatchString(srv.traffic.String()) {
		t.Fatalf("no UID SEARCH SINCE:\n%s", srv.traffic)
	}
	metas, err := src.Meta(ctx, all)
	if err != nil || len(metas) != 2 {
		t.Fatalf("%v %v", metas, err)
	}
	var second Meta
	for _, m := range metas {
		if m.UID == all[1] {
			second = m
		}
	}
	if second.Err != nil || len(second.Parts) != 4 || !second.InternalDate.Equal(day(5)) {
		t.Fatalf("%+v", second)
	}
	pdf := second.Parts[2]
	if pdf.Type != "application/pdf" || sectionName(pdf.Section) != "2" || pdf.Encoding != "base64" || pdf.Disposition != "attachment" {
		t.Fatalf("%+v", pdf)
	}
	data, complete, err := src.Part(ctx, second.UID, pdf.Section, 1<<20)
	if err != nil || !complete {
		t.Fatal(err, complete)
	}
	decoded, _, err := decodePart(pdf, data, MaxPDFBytes)
	if err != nil || string(decoded) != fakePDF {
		t.Fatalf("%v %q", err, decoded)
	}
	// A part longer than the limit comes back cut, and says so.
	data, complete, err = src.Part(ctx, second.UID, pdf.Section, 10)
	if err != nil || complete || len(data) != 10 {
		t.Fatalf("%v %v %d", err, complete, len(data))
	}
	// A single-part message's body is part 1.
	var first Meta
	for _, m := range metas {
		if m.UID == all[0] {
			first = m
		}
	}
	if len(first.Parts) != 1 || sectionName(first.Parts[0].Section) != "1" {
		t.Fatalf("%+v", first.Parts)
	}
	text, _, err := src.Part(ctx, first.UID, []int{1}, 1<<20)
	if err != nil || !strings.Contains(string(text), "usage tiers") {
		t.Fatalf("%v %q", err, text)
	}
}

func raw3() string {
	return `From: a@example.com
Subject: Contract
Message-ID: <c@example.com>
MIME-Version: 1.0
Content-Type: multipart/mixed; boundary="outer"

--outer
Content-Type: multipart/alternative; boundary="inner"

--inner
Content-Type: text/plain; charset=utf-8

The contract is attached.
--inner
Content-Type: text/html; charset=utf-8

<p>The contract is attached.</p>
--inner--
--outer
Content-Type: application/pdf; name="contract.pdf"
Content-Disposition: attachment; filename="contract.pdf"
Content-Transfer-Encoding: base64

` + b64(fakePDF) + `
--outer
Content-Type: image/png; name="photo.png"
Content-Disposition: attachment; filename="photo.png"
Content-Transfer-Encoding: base64

` + b64("PNG secret pixels") + `
--outer--
`
}

// TestIMAPSyncChangesNothing runs a whole sync against the server and checks
// the promise: the mailbox is examined, never selected for writing; bodies
// are peeked; no command that changes anything is sent; the unread state of
// every message is what it was; nothing from Spam or Trash is written; and
// the attachment that is not a PDF is never fetched.
func TestIMAPSyncChangesNothing(t *testing.T) {
	srv := newIMAPServer(t, gmailBoxes)
	at := time.Date(2025, 3, 5, 12, 0, 0, 0, time.UTC)
	srv.append(t, "[Gmail]/All Mail", plainMessage, at)              // unread
	srv.append(t, "[Gmail]/All Mail", raw3(), at, imap.FlagSeen)     // read
	srv.append(t, "[Gmail]/Spam", message(98, "Spam offer"), at)     // not in All Mail
	srv.append(t, "[Gmail]/Trash", message(99, "Trashed thing"), at) // not in All Mail
	before := seenFlags(t, srv, "[Gmail]/All Mail")
	if before != ";\\Seen;" {
		t.Fatalf("flags before %q", before)
	}

	folder := filepath.Join(t.TempDir(), "mail")
	src := srv.source(testPassword)
	res, err := Sync(context.Background(), Options{Folder: folder, Address: testUser, Source: src})
	if err != nil || res.Fetched != 2 || res.Skipped != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if after := seenFlags(t, srv, "[Gmail]/All Mail"); after != before {
		t.Fatalf("the flags changed: %s -> %s", before, after)
	}
	sent := clientLines(srv.traffic.String())
	for _, forbidden := range []string{" STORE ", " COPY ", " MOVE ", " EXPUNGE", " APPEND ", " DELETE ", " SELECT ", " UID STORE", " UID COPY", " UID MOVE", " UID EXPUNGE", "BODY["} {
		for _, line := range sent {
			if strings.Contains(strings.ToUpper(line), forbidden) {
				t.Errorf("the client sent %q", line)
			}
		}
	}
	joined := strings.Join(sent, "\n")
	if !strings.Contains(joined, ` EXAMINE "[Gmail]/All Mail"`) || !strings.Contains(joined, "BODY.PEEK[") {
		t.Fatalf("no EXAMINE or no BODY.PEEK:\n%s", joined)
	}
	// The image is part 3 of the second message; it was never asked for.
	if regexp.MustCompile(`BODY\.PEEK\[3\]`).MatchString(joined) {
		t.Fatalf("the image was fetched:\n%s", joined)
	}
	var all []string
	filepath.Walk(folder, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			data, _ := os.ReadFile(p)
			all = append(all, string(data))
		}
		return nil
	})
	text := strings.Join(all, "\n")
	if strings.Contains(text, "Spam offer") || strings.Contains(text, "Trashed thing") || strings.Contains(text, "PNG secret") {
		t.Fatal("Spam, Trash, or the image reached the folder")
	}
	if !strings.Contains(text, "usage tiers") || !strings.Contains(text, "%PDF-") {
		t.Fatal("the mail is missing")
	}
}

// clientLines are the lines the client sent: in the server's debug log they
// are the tagged commands, which start with a tag and a space.
func clientLines(log string) []string {
	var out []string
	tagged := regexp.MustCompile(`^[A-Za-z0-9]+ [A-Z]`)
	for _, line := range strings.Split(log, "\n") {
		line = strings.TrimRight(line, "\r")
		if tagged.MatchString(line) && !strings.HasPrefix(line, "* ") {
			out = append(out, line)
		}
	}
	return out
}

// seenFlags is the flags of every message in a mailbox, fetched in a
// separate read-only session.
func seenFlags(t *testing.T, srv *imapServer, mailbox string) string {
	t.Helper()
	c := srv.source(testPassword)
	defer c.Close()
	if _, err := c.Open(context.Background()); err != nil {
		t.Fatal(err)
	}
	cmd := c.client.Fetch(imap.SeqSetNum(1, 2), &imap.FetchOptions{Flags: true, UID: true})
	msgs, err := cmd.Collect()
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(strings.Join(stringFlags(m.Flags), ",") + ";")
	}
	return b.String()
}

// The parsed structure is refused above maxStructureParts, so the Part slice
// cannot grow without bound even if the connection guard is bypassed.
func TestFlattenRefusesAWideStructure(t *testing.T) {
	children := make([]imap.BodyStructure, maxStructureParts+1)
	for i := range children {
		children[i] = &imap.BodyStructureSinglePart{Type: "text", Subtype: "plain", Encoding: "7bit", Size: 1}
	}
	if _, err := flatten(&imap.BodyStructureMultiPart{Children: children}); err == nil {
		t.Fatal("a structure above the part limit was accepted")
	}
}

// The library's parse error is classified as a response error, not a
// network failure, so the sync can isolate the message.
func TestAParseErrorIsAResponseError(t *testing.T) {
	s := &IMAP{}
	err := s.fail(context.Background(), context.Background(),
		errors.New(`in response-data: in body-type-mpart: imapwire: expected '(', got "N"`))
	var re *ResponseError
	if !errors.As(err, &re) {
		t.Fatalf("%T %v", err, err)
	}
	err = s.fail(context.Background(), context.Background(), errors.New("read tcp: connection reset by peer"))
	var ne *NetworkError
	if !errors.As(err, &ne) {
		t.Fatalf("%T %v", err, err)
	}
}
