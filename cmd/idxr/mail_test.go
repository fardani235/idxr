package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"idxr/internal/config"
	"idxr/internal/llm"
	"idxr/internal/mail"
)

// mailbox is a fake Gmail account for the command tests: plain-text
// messages, a password it accepts, and a record of how it was used.
type mailbox struct {
	mu       sync.Mutex
	password string
	messages map[uint32]string
	// onPart, when set, runs before each part is served.
	onPart func()
	// logins are the passwords it was given.
	logins []string
	opens  int
}

func newMailbox(n int) *mailbox {
	m := &mailbox{password: "app pass word", messages: map[uint32]string{}}
	for i := 1; i <= n; i++ {
		m.messages[uint32(i)] = fmt.Sprintf("From: a@example.com\r\nSubject: Note %d\r\nMessage-ID: <n%d@example.com>\r\n"+
			"Date: Tue, 04 Mar 2025 09:15:00 +0000\r\n\r\nbody %d\r\n", i, i, i)
	}
	return m
}

func (m *mailbox) source(address, password string) mail.Source {
	return &mailboxSource{m: m, password: password}
}

type mailboxSource struct {
	m        *mailbox
	password string
}

func (s *mailboxSource) Open(ctx context.Context) (mail.Mailbox, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	s.m.logins = append(s.m.logins, s.password)
	s.m.opens++
	if s.password != s.m.password {
		return mail.Mailbox{}, &mail.AuthError{Text: "[AUTHENTICATIONFAILED] Invalid credentials"}
	}
	return mail.Mailbox{Name: "[Gmail]/All Mail", UIDValidity: 1}, ctx.Err()
}

func (s *mailboxSource) UIDs(ctx context.Context) ([]uint32, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	var out []uint32
	for u := range s.m.messages {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

func (s *mailboxSource) UIDsSince(ctx context.Context, day time.Time) ([]uint32, error) {
	return s.UIDs(ctx)
}

func (s *mailboxSource) Meta(ctx context.Context, uids []uint32) ([]mail.Meta, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	var out []mail.Meta
	for _, u := range uids {
		raw, ok := s.m.messages[u]
		if !ok {
			continue
		}
		header, body, _ := strings.Cut(raw, "\r\n\r\n")
		out = append(out, mail.Meta{UID: u, InternalDate: time.Date(2025, 3, 4, 0, 0, 0, 0, time.UTC),
			Header: []byte(header + "\r\n\r\n"),
			Parts:  []mail.Part{{Section: []int{1}, Type: "text/plain", Size: int64(len(body))}}})
	}
	return out, ctx.Err()
}

func (s *mailboxSource) Part(ctx context.Context, uid uint32, section []int, limit int64) ([]byte, bool, error) {
	if s.m.onPart != nil {
		s.m.onPart()
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	_, body, _ := strings.Cut(s.m.messages[uid], "\r\n\r\n")
	return []byte(body), true, nil
}

func (s *mailboxSource) Close() error { return nil }

// mailDesk is a desk with a fake account and a keyring per account.
type mailDesk struct {
	*desk
	box     *mailbox
	keyring map[string]*llm.MemorySecrets
}

func newMailDesk(t *testing.T, n int) *mailDesk {
	d := &mailDesk{desk: newDesk(t), box: newMailbox(n), keyring: map[string]*llm.MemorySecrets{}}
	d.desk.mailSource = d.box.source
	return d
}

// run runs a command with a keyring that keeps one entry per account.
func (d *mailDesk) runIn(in invocation, args ...string) result {
	d.t.Helper()
	command, rest := dispatch(args)
	if command != "mail" {
		d.t.Fatalf("%v is not the mail command", args)
	}
	var stdout, stderr strings.Builder
	e := d.env(in, &stdout, &stderr)
	e.secretsFor = func(account string) llm.SecretStore {
		if d.keyring[account] == nil {
			d.keyring[account] = &llm.MemorySecrets{Unavailable: d.secrets.Unavailable}
		}
		return d.keyring[account]
	}
	status := runCommand(e, command, rest)
	return result{status, stdout.String(), stderr.String()}
}

func (d *mailDesk) run(args ...string) result {
	d.t.Helper()
	return d.runIn(invocation{stdin: strings.NewReader("")}, args...)
}

// setUp saves the account as setup would, without running it.
func (d *mailDesk) setUp(folder string) {
	d.t.Helper()
	d.configure(func(c *config.Config) { c.Mail = config.Mail{Address: "me@example.com", Folder: folder} })
	d.keyring["mail:me@example.com"] = &llm.MemorySecrets{Value: d.box.password}
}

func (d *mailDesk) mailFolder() string {
	return filepath.Join(d.base, "data", "idxr", "mail", "me@example.com")
}

func mailDocument(t *testing.T, stdout string, keys ...string) map[string]any {
	t.Helper()
	if strings.Count(stdout, "\n") != 1 {
		t.Fatalf("not one document: %q", stdout)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("%v: %q", err, stdout)
	}
	var got []string
	for k := range doc {
		got = append(got, k)
	}
	sort.Strings(got)
	sort.Strings(keys)
	if !reflect.DeepEqual(got, keys) {
		t.Fatalf("keys %v, want %v", got, keys)
	}
	return doc
}

var (
	syncKeys   = []string{"version", "command", "action", "ok", "address", "folder", "fetched", "skipped", "removed", "failed", "bound", "dry_run", "problems", "error"}
	statusKeys = []string{"version", "command", "action", "ok", "address", "folder", "last_sync", "last_error", "messages", "problems", "error"}
	setupKeys  = []string{"version", "command", "action", "ok", "address", "folder", "problems", "error"}
)

func TestMailDispatch(t *testing.T) {
	if c, rest := dispatch([]string{"mail", "sync"}); c != "mail" || len(rest) != 1 {
		t.Fatalf("%q %v", c, rest)
	}
	if c, _ := dispatch([]string{"./mail"}); c != "" {
		t.Fatal("./mail is a command")
	}
}

func TestMailUsageErrors(t *testing.T) {
	d := newMailDesk(t, 1)
	d.setUp("")
	for _, args := range [][]string{
		{"mail"}, {"mail", "fetch"}, {"mail", "sync", "--bogus"}, {"mail", "sync", "--folder", d.notes},
		{"mail", "sync", "extra"}, {"mail", "sync", "--since", "2025-13-01"}, {"mail", "sync", "--since", "yesterday"},
		{"mail", "sync", "--since", "2025-01-01", "--all"}, {"mail", "status", "--bogus"}, {"mail", "setup", "--folder", "x"},
		{"mail", "setup", "--mail-address", ""},
	} {
		r := d.run(args...)
		if r.status != exitUsage || r.stdout != "" || !strings.HasPrefix(r.stderr, "") {
			t.Errorf("%v: status %d, stdout %q", args, r.status, r.stdout)
		}
	}
	// A document is still written for a usage error when one was asked for.
	r := d.run("mail", "sync", "--json", "--bogus")
	if r.status != exitUsage {
		t.Fatal(r.status)
	}
	doc := mailDocument(t, r.stdout, syncKeys...)
	if doc["ok"] != false || !strings.Contains(doc["error"].(string), "--help") {
		t.Fatalf("%v", doc)
	}
	for _, args := range [][]string{{"mail", "--help"}, {"mail", "sync", "--help"}, {"mail", "setup", "-h"}, {"mail", "status", "--help"}} {
		if r := d.run(args...); r.status != exitOK || !strings.Contains(r.stderr, "Usage:") {
			t.Errorf("%v: %d %q", args, r.status, r.stderr)
		}
	}
}

func TestMailSetupWithoutATerminal(t *testing.T) {
	d := newMailDesk(t, 0)
	d.environ[config.MailPasswordEnv] = d.box.password
	r := d.run("mail", "setup", "--mail-address", "Me@Example.com")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "Mail is set up for Me@Example.com") || !strings.Contains(r.stdout, "keyring") {
		t.Fatalf("%q", r.stdout)
	}
	if got := d.keyring["mail:me@example.com"]; got == nil || got.Value != d.box.password {
		t.Fatalf("keyring %+v", d.keyring)
	}
	data, err := os.ReadFile(d.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), d.box.password) || strings.Contains(string(data), "pass word") {
		t.Fatalf("the password is in the configuration:\n%s", data)
	}
	cfg, _, err := config.Load(d.cfgPath)
	if err != nil || cfg.Mail.Address != "Me@Example.com" || cfg.Mail.Folder != "" {
		t.Fatalf("%+v %v", cfg.Mail, err)
	}
	// The password was checked with the server before anything was written.
	if fmt.Sprint(d.box.logins) != "["+d.box.password+"]" {
		t.Fatalf("logins %v", d.box.logins)
	}
}

func TestMailSetupWithATerminalAsks(t *testing.T) {
	d := newMailDesk(t, 0)
	asked := 0
	d.desk.readPassword = func() (string, error) { asked++; return d.box.password + "\n", nil }
	r := d.runIn(invocation{stdin: strings.NewReader("me@example.com\n")}, "mail", "setup")
	// stdin given means no terminal in the desk; run with a terminal:
	if r.status == exitOK {
		t.Fatalf("setup without a terminal or address succeeded: %+v", r)
	}
	var stdout, stderr strings.Builder
	e := d.env(invocation{}, &stdout, &stderr)
	e.stdin = strings.NewReader("me@example.com\n")
	e.secretsFor = func(account string) llm.SecretStore {
		if d.keyring[account] == nil {
			d.keyring[account] = &llm.MemorySecrets{}
		}
		return d.keyring[account]
	}
	status := runCommand(e, "mail", []string{"setup"})
	if status != exitOK || asked != 1 {
		t.Fatalf("%d asked %d: %s %s", status, asked, stdout.String(), stderr.String())
	}
	if strings.Contains(stderr.String(), d.box.password) || strings.Contains(stdout.String(), d.box.password) {
		t.Fatal("the password was shown")
	}
	if !strings.Contains(stderr.String(), "Gmail address: ") || !strings.Contains(stderr.String(), "App password for me@example.com") {
		t.Fatalf("%q", stderr.String())
	}
	if d.keyring["mail:me@example.com"].Value != d.box.password {
		t.Fatal("not stored")
	}
}

func TestMailSetupWithAWrongPassword(t *testing.T) {
	d := newMailDesk(t, 0)
	d.environ[config.MailPasswordEnv] = "wrong password"
	r := d.run("mail", "setup", "--json", "--mail-address", "me@example.com")
	wantStatus(t, r, exitFailure)
	doc := mailDocument(t, r.stdout, setupKeys...)
	msg := doc["error"].(string)
	for _, want := range []string{"app password", "2-Step Verification", "Nothing was written"} {
		if !strings.Contains(msg, want) || !strings.Contains(r.stderr, want) {
			t.Errorf("no %q in %q", want, msg)
		}
	}
	if strings.Contains(r.stdout+r.stderr, "wrong password") {
		t.Fatal("the password was quoted")
	}
	if _, err := os.Stat(d.cfgPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the configuration was written")
	}
	if len(d.keyring) > 0 && d.keyring["mail:me@example.com"].Value != "" {
		t.Fatal("the password was stored")
	}
}

func TestMailSetupWithoutAKeyring(t *testing.T) {
	d := newMailDesk(t, 0)
	d.secrets.Unavailable = true
	// No variable either: refused, nothing written, no connection.
	r := d.run("mail", "setup", "--mail-address", "me@example.com")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, config.MailPasswordEnv) || !strings.Contains(r.stderr, "keyring") || d.box.opens != 0 {
		t.Fatalf("%q opens %d", r.stderr, d.box.opens)
	}
	if _, err := os.Stat(d.cfgPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the configuration was written")
	}
	// With the variable: verified, written, nothing stored.
	d.environ[config.MailPasswordEnv] = d.box.password
	r = d.run("mail", "setup", "--json", "--mail-address", "me@example.com")
	wantStatus(t, r, exitOK)
	doc := mailDocument(t, r.stdout, setupKeys...)
	if doc["ok"] != true || doc["address"] != "me@example.com" || doc["folder"] != d.mailFolder() || doc["command"] != "mail" || doc["action"] != "setup" {
		t.Fatalf("%v", doc)
	}
	if k := d.keyring["mail:me@example.com"]; k.Value != "" {
		t.Fatal("stored without a keyring")
	}
	cfg, _, _ := config.Load(d.cfgPath)
	if cfg.Mail.Address != "me@example.com" {
		t.Fatalf("%+v", cfg.Mail)
	}
}

func TestMailSetupKeepsTheRestOfTheFile(t *testing.T) {
	d := newMailDesk(t, 0)
	d.configure(func(c *config.Config) { c.Chat.Backend = config.ChatLocal; c.Chat.LocalModel = "llama3.2" })
	d.environ[config.MailPasswordEnv] = d.box.password
	// A setting from the environment is not written by mail setup.
	d.environ["IDXR_SEARCH"] = "hybrid"
	r := d.run("mail", "setup", "--mail-address", "me@example.com", "--mail-folder", filepath.Join(d.base, "mymail"))
	wantStatus(t, r, exitOK)
	cfg, _, _ := config.Load(d.cfgPath)
	if cfg.Chat.LocalModel != "llama3.2" || cfg.Search.Mode != config.SearchKeyword || cfg.Folder != d.notes ||
		cfg.Mail.Folder != filepath.Join(d.base, "mymail") {
		t.Fatalf("%+v", cfg)
	}
}

func TestMailSetupRefusesAnOverlap(t *testing.T) {
	d := newMailDesk(t, 0)
	d.configure(nil)
	d.environ[config.MailPasswordEnv] = d.box.password
	before, _ := os.ReadFile(d.cfgPath)
	for _, folder := range []string{filepath.Join(d.notes, "mail"), d.notes, d.base, filepath.Join(d.cache, "m")} {
		r := d.run("mail", "setup", "--mail-address", "me@example.com", "--mail-folder", folder)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "mail.folder") || d.box.opens != 0 {
			t.Fatalf("%s: %q", folder, r.stderr)
		}
	}
	r := d.run("mail", "setup", "--mail-address", "Person <me@example.com>")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "mail.address") {
		t.Fatalf("%q", r.stderr)
	}
	after, _ := os.ReadFile(d.cfgPath)
	if string(before) != string(after) {
		t.Fatal("the configuration changed")
	}
}

func TestMailSyncNotSetUp(t *testing.T) {
	d := newMailDesk(t, 1)
	for _, cmd := range []string{"sync", "status"} {
		r := d.run("mail", cmd)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "idxr mail setup") {
			t.Fatalf("%s: %q", cmd, r.stderr)
		}
	}
	d.configure(nil)
	r := d.run("mail", "sync", "--json")
	wantStatus(t, r, exitFailure)
	doc := mailDocument(t, r.stdout, syncKeys...)
	if !strings.Contains(doc["error"].(string), "idxr mail setup") {
		t.Fatalf("%v", doc)
	}
}

func TestMailSyncWithoutAPassword(t *testing.T) {
	d := newMailDesk(t, 1)
	d.setUp("")
	delete(d.keyring, "mail:me@example.com")
	r := d.run("mail", "sync")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, config.MailPasswordEnv) || d.box.opens != 0 {
		t.Fatalf("%q", r.stderr)
	}
	// The variable is used when the keyring has nothing.
	d.environ[config.MailPasswordEnv] = d.box.password
	wantStatus(t, d.run("mail", "sync"), exitOK)
}

func TestMailSyncSummaryAndProgress(t *testing.T) {
	d := newMailDesk(t, 3)
	d.setUp("")
	r := d.run("mail", "sync")
	wantStatus(t, r, exitOK)
	want := "Synced me@example.com into " + d.mailFolder() + " (no date bound): 3 fetched, 0 removed, 0 failed, 0 attachments not downloaded.\n"
	if r.stdout != want {
		t.Fatalf("stdout %q", r.stdout)
	}
	if !strings.Contains(r.stderr, "idxr: syncing me@example.com into ") || !strings.Contains(r.stderr, "fetched 3 of 3 messages") {
		t.Fatalf("stderr %q", r.stderr)
	}
	for _, line := range strings.Split(strings.TrimSuffix(r.stderr, "\n"), "\n") {
		if !strings.HasPrefix(line, "idxr: ") {
			t.Fatalf("stderr line %q", line)
		}
	}
	// Nothing new: status 0.
	r = d.run("mail", "sync", "--quiet")
	wantStatus(t, r, exitOK)
	if r.stderr != "" || !strings.Contains(r.stdout, "0 fetched") {
		t.Fatalf("%+v", r)
	}
	// JSON: the document only.
	delete(d.box.messages, 1)
	d.box.messages[9] = d.box.messages[2]
	r = d.run("mail", "sync", "--json", "--quiet")
	wantStatus(t, r, exitOK)
	doc := mailDocument(t, r.stdout, syncKeys...)
	if doc["ok"] != true || doc["fetched"] != 1.0 || doc["removed"] != 1.0 || doc["failed"] != 0.0 || doc["bound"] != "" ||
		doc["dry_run"] != false || doc["folder"] != d.mailFolder() || doc["address"] != "me@example.com" ||
		doc["version"] != 1.0 || doc["command"] != "mail" || doc["action"] != "sync" || r.stderr != "" {
		t.Fatalf("%v %q", doc, r.stderr)
	}
	// The bound is in the summary and the document.
	r = d.run("mail", "sync", "--json", "--since", "2025-01-02")
	doc = mailDocument(t, r.stdout, syncKeys...)
	if doc["bound"] != "2025-01-02" {
		t.Fatalf("%v", doc)
	}
	r = d.run("mail", "sync")
	if !strings.Contains(r.stdout, "(mail received since 2025-01-02)") {
		t.Fatalf("%q", r.stdout)
	}
	r = d.run("mail", "sync", "--all")
	if !strings.Contains(r.stdout, "(no date bound)") {
		t.Fatalf("%q", r.stdout)
	}
}

func TestMailSyncDryRun(t *testing.T) {
	d := newMailDesk(t, 2)
	d.setUp("")
	r := d.run("mail", "sync", "--dry-run", "--json")
	wantStatus(t, r, exitOK)
	doc := mailDocument(t, r.stdout, syncKeys...)
	if doc["fetched"] != 2.0 || doc["dry_run"] != true {
		t.Fatalf("%v", doc)
	}
	if _, err := os.Stat(d.mailFolder()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a dry run created the folder")
	}
	r = d.run("mail", "sync", "--dry-run")
	if !strings.Contains(r.stdout, "2 messages would be fetched and 0 messages removed. Nothing was written.") {
		t.Fatalf("%q", r.stdout)
	}
}

func TestMailSyncAuthenticationFails(t *testing.T) {
	d := newMailDesk(t, 1)
	d.setUp("")
	d.keyring["mail:me@example.com"].Value = "stale"
	r := d.run("mail", "sync")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "app password") || strings.Contains(r.stderr, "stale") {
		t.Fatalf("%q", r.stderr)
	}
}

func TestMailSyncRefusesAnOverlap(t *testing.T) {
	d := newMailDesk(t, 1)
	d.setUp(filepath.Join(d.notes, "mail"))
	r := d.run("mail", "sync")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "overlaps the indexed folder") || d.box.opens != 0 {
		t.Fatalf("%q", r.stderr)
	}
	if _, err := os.Stat(filepath.Join(d.notes, "mail")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the folder was created in the notes")
	}
	// idxr config reports it too.
	r = d.desk.run("config")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "mail.folder") {
		t.Fatalf("%q", r.stderr)
	}
}

func TestMailLargeSync(t *testing.T) {
	d := newMailDesk(t, mail.LargeSync+1)
	d.setUp("")
	// No terminal, no --yes: refused, nothing fetched.
	r := d.run("mail", "sync", "--json")
	wantStatus(t, r, exitUsage)
	doc := mailDocument(t, r.stdout, syncKeys...)
	if doc["fetched"] != 0.0 || !strings.Contains(doc["error"].(string), "--yes") {
		t.Fatalf("%v", doc)
	}
	// A terminal, and the answer is no.
	var stdout, stderr strings.Builder
	e := d.env(invocation{}, &stdout, &stderr)
	e.stdin = strings.NewReader("n\n")
	e.secretsFor = func(account string) llm.SecretStore { return d.keyring[account] }
	status := runCommand(e, "mail", []string{"sync"})
	if status != exitOK || !strings.Contains(stderr.String(), "Fetch them? [y/N]") ||
		!strings.Contains(stdout.String(), "Nothing was fetched") || !strings.Contains(stdout.String(), "was declined") {
		t.Fatalf("%d %q %q", status, stdout.String(), stderr.String())
	}
	st, err := mail.OpenStateReadOnly(d.mailFolder())
	if err == nil {
		n, _ := st.Count(context.Background())
		st.Close()
		if n != 0 {
			t.Fatalf("%d written", n)
		}
	}
}

func TestMailSyncInterrupted(t *testing.T) {
	d := newMailDesk(t, 5)
	d.setUp("")
	ctx, cancel := context.WithCancel(context.Background())
	n := 0
	d.box.onPart = func() {
		if n++; n == 2 {
			cancel()
		}
	}
	r := d.runIn(invocation{stdin: strings.NewReader(""), ctx: ctx, signal: 2}, "mail", "sync", "--json")
	wantStatus(t, r, 130)
	doc := mailDocument(t, r.stdout, syncKeys...)
	if doc["ok"] != false || !strings.Contains(doc["error"].(string), "interrupted") {
		t.Fatalf("%v", doc)
	}
	d.box.onPart = nil
	r = d.run("mail", "status")
	if !strings.Contains(r.stdout, "the sync was interrupted") {
		t.Fatalf("%q", r.stdout)
	}
	r = d.run("mail", "sync", "--json")
	doc = mailDocument(t, r.stdout, syncKeys...)
	if doc["fetched"] != 4.0 {
		t.Fatalf("resumed with %v", doc["fetched"])
	}
}

func TestMailStatus(t *testing.T) {
	d := newMailDesk(t, 2)
	d.setUp("")
	// Before the first sync.
	r := d.run("mail", "status")
	wantStatus(t, r, exitOK)
	for _, want := range []string{"address     me@example.com\n", "folder      " + d.mailFolder() + " (default)\n",
		"last sync   never; run idxr mail sync\n", "messages    0\n"} {
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("no %q in %q", want, r.stdout)
		}
	}
	if _, err := os.Stat(d.mailFolder()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("status created the folder")
	}
	wantStatus(t, d.run("mail", "sync"), exitOK)
	r = d.run("mail", "status", "--json")
	wantStatus(t, r, exitOK)
	doc := mailDocument(t, r.stdout, statusKeys...)
	if doc["messages"] != 2.0 || doc["last_sync"] == "" || doc["last_error"] != "" || doc["ok"] != true || doc["action"] != "status" {
		t.Fatalf("%v", doc)
	}
	lastSync := doc["last_sync"]
	// A later failure is shown with the earlier success.
	d.keyring["mail:me@example.com"].Value = "stale"
	wantStatus(t, d.run("mail", "sync"), exitFailure)
	r = d.run("mail", "status", "--json")
	doc = mailDocument(t, r.stdout, statusKeys...)
	if doc["last_sync"] != lastSync || !strings.Contains(doc["last_error"].(string), "refused") || doc["messages"] != 2.0 {
		t.Fatalf("%v", doc)
	}
	r = d.run("mail", "status")
	if !strings.Contains(r.stdout, "last error  ") {
		t.Fatalf("%q", r.stdout)
	}
	// A state that cannot be read.
	os.WriteFile(filepath.Join(d.mailFolder(), mail.StateFile), []byte("garbage that is not a database at all, long enough"), 0o600)
	wantStatus(t, d.run("mail", "status"), exitFailure)
}

func TestMailCommandsConfig(t *testing.T) {
	d := newMailDesk(t, 0)
	d.configure(nil)
	folder := filepath.Join(d.base, "my mail")
	r := d.desk.run("config", "set", "--mail-address", "a@example.com", "--mail-folder", folder)
	wantStatus(t, r, exitOK)
	cfg, _, _ := config.Load(d.cfgPath)
	if cfg.Mail.Address != "a@example.com" || cfg.Mail.Folder != folder {
		t.Fatalf("%+v", cfg.Mail)
	}
	r = d.desk.run("config")
	if !strings.Contains(r.stdout, "mail           address a@example.com, folder "+folder+"\n") {
		t.Fatalf("%q", r.stdout)
	}
	r = d.desk.run("config", "set", "--mail-folder", "")
	wantStatus(t, r, exitOK)
	r = d.desk.run("config")
	want := "mail           address a@example.com, folder " + filepath.Join(d.base, "data", "idxr", "mail", "a@example.com") + " (default)\n"
	if !strings.Contains(r.stdout, want) {
		t.Fatalf("%q", r.stdout)
	}
	d.environ["IDXR_MAIL_ADDRESS"] = "Person <a@example.com>"
	r = d.desk.run("config")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "mail.address") || !strings.Contains(r.stderr, "IDXR_MAIL_ADDRESS") {
		t.Fatalf("%q", r.stderr)
	}
}

func TestMailOutputIsSafeForATerminal(t *testing.T) {
	d := newMailDesk(t, 0)
	d.box.messages[1] = "From: a@example.com\r\nSubject: =?UTF-8?B?" +
		"cGF5GzJKG10wO3B3bmVkB+KAri5leGUNCmlkeHI6IGZvcmdlZA==?=\r\n\r\nx\r\n"
	d.setUp("")
	r := d.run("mail", "sync")
	wantStatus(t, r, exitOK)
	for _, bad := range []string{"\x1b", "\x07", "\u202e", "\r"} {
		if strings.Contains(r.stdout+r.stderr, bad) {
			t.Fatalf("%q in %q %q", bad, r.stdout, r.stderr)
		}
	}
}
