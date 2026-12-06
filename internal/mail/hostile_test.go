package mail

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResponseGuard(t *testing.T) {
	ok := func(chunks ...string) {
		t.Helper()
		g := &responseGuard{maxDepth: 4, maxBytes: 64}
		for _, c := range chunks {
			if err := g.scan([]byte(c)); err != nil {
				t.Fatalf("%q: %v", chunks, err)
			}
		}
	}
	bad := func(want string, chunks ...string) {
		t.Helper()
		g := &responseGuard{maxDepth: 4, maxBytes: 64}
		var err error
		for _, c := range chunks {
			if err = g.scan([]byte(c)); err != nil {
				break
			}
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%q: %v, want %q", chunks, err, want)
		}
		if g.scan([]byte("x")) == nil {
			t.Fatal("the guard forgot its error")
		}
	}
	ok("* 1 FETCH ((((x))))\r\n", "* 2 FETCH ((((y))))\r\n")
	bad("nested", "* 1 FETCH (((((x)))))\r\n")
	// Parentheses inside a quoted string or a literal are not nesting, and
	// a literal can arrive in pieces.
	ok(`* 1 FETCH ("((((((\"((((" x)` + "\r\n")
	ok("* 1 FETCH (BODY[] {10}\r\n((((", "((((((", " x)\r\n")
	ok(`* LIST () "/" {5}`+"\r\n((((( x\r\n", "* STATUS {3}\r\n(((\r\n")
	// A literal anywhere else is refused: the library reads such a line as
	// text, so the guard must not skip what follows.
	bad("literal in a response that has none", "* OK note {8}\r\n((((((((")
	bad("literal in a response that has none", "T1 OK {3}\r\n")
	bad("literal in a response that has none", "* 3 EXISTS {3}\r\n")
	bad("literal in a response that has none", "+ {3}\r\n")
	// A line break ends a response, so unbalanced text does not add up.
	ok("* OK ((( \r\n", "* OK ((( \r\n", "* OK ((( \r\n")
	// Size: a response, literals included, and a literal announced too big.
	bad("larger than", strings.Repeat("a", 65))
	bad("larger than", "* 1 FETCH (BODY[] {60}\r\n", strings.Repeat("b", 60))
	bad("announced a literal", "* 1 FETCH (BODY[] {999999}\r\n")
	// The kind of a line is read again after each line break.
	bad("literal in a response that has none", "* 1 FETCH (UID 1)\r\n* OK {3}\r\n")
	ok(strings.Repeat("a", 40)+"\r\n", strings.Repeat("a", 40)+"\r\n")
	// Something that only looks like a literal is text.
	ok("* OK [ALERT] {x} ((((\r\n")
}

// scriptedServer answers IMAP commands with canned responses, over plain
// TCP, to play a server that misbehaves.
func scriptedServer(t *testing.T, answer func(tag, command string) string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				fmt.Fprint(conn, "* OK [CAPABILITY IMAP4rev1 SPECIAL-USE] ready\r\n")
				r := bufio.NewReader(conn)
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					tag, command, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
					if _, err := fmt.Fprint(conn, answer(tag, command)); err != nil {
						return
					}
				}
			}()
		}
	}()
	return ln.Addr().String()
}

// gmailLike answers the commands of an ordinary open, and leaves the rest
// to more.
func gmailLike(more func(tag, command string) string) func(tag, command string) string {
	return func(tag, command string) string {
		switch {
		case strings.HasPrefix(command, "LOGIN"):
			return tag + " OK logged in\r\n"
		case strings.HasPrefix(command, "LIST"):
			return "* LIST (\\HasNoChildren \\All) \"/\" \"[Gmail]/All Mail\"\r\n" + tag + " OK done\r\n"
		case strings.HasPrefix(command, "EXAMINE"):
			return "* 3 EXISTS\r\n* OK [UIDVALIDITY 9] ok\r\n" + tag + " OK [READ-ONLY] done\r\n"
		case strings.HasPrefix(command, "LOGOUT"):
			return "* BYE\r\n" + tag + " OK bye\r\n"
		}
		if a := more(tag, command); a != "" {
			return a
		}
		return tag + " BAD unexpected\r\n"
	}
}

func openScripted(t *testing.T, more func(tag, command string) string) *IMAP {
	t.Helper()
	addr := scriptedServer(t, gmailLike(more))
	src := NewIMAP(IMAPOptions{Address: addr, Username: "u", Password: "p", Insecure: true})
	t.Cleanup(func() { src.Close() })
	if _, err := src.Open(context.Background()); err != nil {
		t.Fatal(err)
	}
	return src
}

func TestADeepStructureDoesNotCrash(t *testing.T) {
	deep := "* 1 FETCH (UID 5 BODYSTRUCTURE " + strings.Repeat("(", 3<<20) + "\r\n"
	for name, answer := range map[string]string{
		"plain": deep,
		// A literal announced in a line the library reads as text cannot
		// make the guard skip the structure that follows.
		"behind a text literal": "* OK note {8388608}\r\n" + deep,
	} {
		src := openScripted(t, func(tag, command string) string {
			if strings.HasPrefix(command, "UID FETCH") {
				return answer
			}
			return ""
		})
		_, err := src.Meta(context.Background(), []uint32{5})
		var pe *ProtocolError
		if !errors.As(err, &pe) {
			t.Fatalf("%s: err %T %v", name, err, err)
		}
	}
	// A nested structure sent with an answer to a search is caught too.
	src := openScripted(t, func(tag, command string) string {
		if strings.HasPrefix(command, "UID SEARCH") {
			return "* OK {5}\r\n" + deep
		}
		return ""
	})
	if _, err := src.UIDs(context.Background()); err == nil {
		t.Fatal("no error")
	}
}

func TestASearchAnswerThatCannotBeTrusted(t *testing.T) {
	for name, reply := range map[string]string{
		"sequence numbers": `* ESEARCH (TAG "%s") ALL 1:3` + "\r\n",
		"empty":            "* SEARCH\r\n",
		"short":            "* SEARCH 1\r\n",
	} {
		src := openScripted(t, func(tag, command string) string {
			if strings.HasPrefix(command, "UID SEARCH") {
				r := reply
				if strings.Contains(r, "%s") {
					r = fmt.Sprintf(r, tag)
				}
				return r + tag + " OK done\r\n"
			}
			return ""
		})
		uids, err := src.UIDs(context.Background())
		var pe *ProtocolError
		if !errors.As(err, &pe) {
			t.Errorf("%s: %v %v", name, uids, err)
		}
	}
	// The ordinary answer passes.
	src := openScripted(t, func(tag, command string) string {
		if strings.HasPrefix(command, "UID SEARCH") {
			return "* SEARCH 4 5 6\r\n" + tag + " OK done\r\n"
		}
		return ""
	})
	if uids, err := src.UIDs(context.Background()); err != nil || fmt.Sprint(uids) != "[4 5 6]" {
		t.Fatalf("%v %v", uids, err)
	}
}

func TestAServerThatStopsAnswering(t *testing.T) {
	src := openScripted(t, func(tag, command string) string {
		if strings.HasPrefix(command, "UID SEARCH") {
			return "* SEARCH 1" // and nothing more
		}
		return ""
	})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := src.UIDs(ctx)
	if err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("%v after %v", err, time.Since(start))
	}
}

func TestAFailedSearchRemovesNothing(t *testing.T) {
	d := newSyncDesk(t, 3)
	d.mustSync(nil)
	failing := &searchFails{fakeSource: d.src}
	_, err := Sync(context.Background(), Options{Folder: d.folder, Address: "me@example.com", Source: failing})
	if err == nil || len(d.files()) != 3 || len(d.recorded()) != 3 {
		t.Fatalf("%v %v", err, d.files())
	}
}

type searchFails struct{ *fakeSource }

func (s *searchFails) UIDs(context.Context) ([]uint32, error) {
	return nil, &ProtocolError{Text: "the server reports 3 messages in the mailbox, and its search found 0"}
}

func TestAnAttachmentThatCannotBeFetchedIsTriedAgain(t *testing.T) {
	d := newSyncDesk(t, 0)
	d.src.add(1, raw3(), received)
	// The text part is served; the PDF is not.
	d.src.partErr, d.src.failAfter = &ProtocolError{Text: "NO try later"}, 1
	res := d.mustSync(nil)
	if res.Fetched != 0 || res.Failed != 1 || len(d.files()) != 0 {
		t.Fatalf("%+v %v", res, d.files())
	}
	d.src.partErr = nil
	res = d.mustSync(nil)
	if res.Fetched != 1 || len(d.files()) != 2 {
		t.Fatalf("%+v %v", res, d.files())
	}
}

func TestThePDFsOfAMessageAreBounded(t *testing.T) {
	old := messagePDFBudget
	messagePDFBudget = int64(len(fakePDF))*2 + 1
	defer func() { messagePDFBudget = old }()
	raw := "From: a@example.com\nSubject: many\nContent-Type: multipart/mixed; boundary=\"b\"\n\n--b\nContent-Type: text/plain\n\nx\n"
	for i := 0; i < 3; i++ {
		raw += "--b\nContent-Type: application/pdf\nContent-Transfer-Encoding: base64\n\n" + b64(fakePDF) + "\n"
	}
	raw += "--b--\n"
	r, stats, _ := mustRender(t, raw)
	if len(r.pdfs) != 2 || stats.skipped != 1 {
		t.Fatalf("%d written, %+v", len(r.pdfs), stats)
	}
}

func TestAForeignFolderIsRefused(t *testing.T) {
	d := newSyncDesk(t, 1)
	os.MkdirAll(filepath.Join(d.folder, ".tmp-keep"), 0o700)
	os.MkdirAll(filepath.Join(d.folder, "2025", "03", "2025-03-04-1-0123abcd"), 0o700)
	os.WriteFile(filepath.Join(d.folder, ".bashrc"), []byte("mine"), 0o600)
	_, err := d.sync(nil)
	var fe *ForeignFolderError
	if !errors.As(err, &fe) || d.src.opened != 0 {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Stat(filepath.Join(d.folder, "2025", "03", "2025-03-04-1-0123abcd")); err != nil {
		t.Fatal("a directory in a foreign folder was removed")
	}
	// Once the folder is the sync's own, a hidden directory at the top is
	// left alone.
	os.Remove(filepath.Join(d.folder, ".bashrc"))
	os.RemoveAll(filepath.Join(d.folder, ".tmp-keep"))
	d.mustSync(nil)
	os.MkdirAll(filepath.Join(d.folder, ".tmp-keep"), 0o700)
	d.mustSync(nil)
	if _, err := os.Stat(filepath.Join(d.folder, ".tmp-keep")); err != nil {
		t.Fatal("a hidden directory at the top of the folder was removed")
	}
}

func TestAPlantedTriggerIsRefused(t *testing.T) {
	d := newSyncDesk(t, 2)
	d.mustSync(nil)
	db, err := sql.Open("sqlite", stateDSN(filepath.Join(d.folder, StateFile), false))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER planted AFTER INSERT ON failed BEGIN DELETE FROM mailboxes; END`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := OpenStateReadOnly(d.folder); !isDamage(err) {
		t.Fatalf("read-only open: %v", err)
	}
	res := d.mustSync(nil)
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "damaged") || len(d.recorded()) != 2 {
		t.Fatalf("%+v", res)
	}
}

func TestALargeBodyIsCutBeforeItIsWorkedOn(t *testing.T) {
	html := []byte(strings.Repeat("<p><a href='https://e.com'>x</a></p>", MaxHTMLBytes/30))
	start := time.Now()
	text, cut := prepareBody(html, true)
	if !cut || len(text) > MaxBodyBytes || time.Since(start) > 20*time.Second {
		t.Fatalf("cut %v, %d bytes, %v", cut, len(text), time.Since(start))
	}
	plain := []byte(strings.Repeat("From: x\nSent: y\n", MaxTextFetchBytes/16))
	text, cut = prepareBody(plain, false)
	if !cut || len(text) > MaxBodyBytes {
		t.Fatalf("cut %v, %d bytes", cut, len(text))
	}
}

// A structure can be wide without being deep. The guard counts lists, so a
// flat structure with a million leaves is refused before it is parsed.
func TestResponseGuardRefusesAWideStructure(t *testing.T) {
	g := &responseGuard{maxLists: 4}
	if err := g.scan([]byte("* 1 FETCH ((x)(x)(x)(x)(x))\r\n")); err == nil || !strings.Contains(err.Error(), "more than 4 lists") {
		t.Fatalf("wide structure: %v", err)
	}
	// The count belongs to one response: the next line starts again.
	g = &responseGuard{maxLists: 2}
	if err := g.scan([]byte("* 1 FETCH ((x))\r\n* 2 FETCH ((y))\r\n")); err != nil {
		t.Fatalf("the list count did not reset after a response: %v", err)
	}
}

// A wide BODYSTRUCTURE from a server is refused on the connection, so the
// library never builds a large tree for it.
func TestAWideStructureIsRefused(t *testing.T) {
	var b strings.Builder
	b.WriteString("* 1 FETCH (UID 5 BODYSTRUCTURE (")
	for i := 0; i < 5000; i++ {
		b.WriteString(`("TEXT" "PLAIN" NIL NIL NIL "7BIT" 1 1)`)
	}
	b.WriteString(" \"MIXED\"))\r\n")
	src := openScripted(t, func(tag, command string) string {
		if strings.HasPrefix(command, "UID FETCH") {
			return b.String()
		}
		return ""
	})
	_, err := src.Meta(context.Background(), []uint32{5})
	var pe *ProtocolError
	if !errors.As(err, &pe) {
		t.Fatalf("err %T %v", err, err)
	}
}

// A message whose structure the library cannot parse is isolated on a new
// connection; the other messages in the batch are still returned.
func TestAStructureParseErrorIsIsolated(t *testing.T) {
	src := openScripted(t, func(tag, command string) string {
		if !strings.HasPrefix(command, "UID FETCH ") {
			return ""
		}
		fields := strings.Fields(command)
		set := ""
		if len(fields) > 2 {
			set = fields[2]
		}
		if strings.Contains(set, "2") {
			return "* 2 FETCH (UID 2 BODYSTRUCTURE (NIL))\r\n" + tag + " OK done\r\n"
		}
		return "* 1 FETCH (UID 1 BODYSTRUCTURE (\"TEXT\" \"PLAIN\" NIL NIL NIL \"7BIT\" 1 1))\r\n" + tag + " OK done\r\n"
	})
	metas, err := src.Meta(context.Background(), []uint32{1, 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(metas) != 2 {
		t.Fatalf("metas = %d, want 2", len(metas))
	}
	if metas[0].UID != 1 || metas[0].Err != nil {
		t.Fatalf("the good message: %+v", metas[0])
	}
	if metas[1].UID != 2 {
		t.Fatalf("the bad message: %+v", metas[1])
	}
	var re *ResponseError
	if !errors.As(metas[1].Err, &re) {
		t.Fatalf("the bad message has %T %v", metas[1].Err, metas[1].Err)
	}
}
