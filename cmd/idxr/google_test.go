package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"idxr/internal/config"
	"idxr/internal/gdocs"
	"idxr/internal/gdocs/gdocstest"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

const googleAccount = "person@gmail.com"

// newGoogleDesk is a desk whose google command talks to a fake Google.
func newGoogleDesk(t *testing.T) (*desk, *gdocstest.Server) {
	d := newDesk(t)
	srv := gdocstest.New(t)
	d.googleEndpoints = srv.Endpoints()
	d.googleOpen = srv.Browser()
	d.googleConsentTimeout = 5 * time.Second
	d.readPassword = func() (string, error) { return gdocstest.ClientSecret, nil }
	d.googleConfirm = func(string) (bool, error) { return true, nil }
	return d, srv
}

// grant puts a completed setup on the desk: the public values in the
// configuration and the two secrets in the keyring.
func (d *desk) grant(fn func(*config.Config)) {
	d.t.Helper()
	d.configure(func(c *config.Config) {
		c.Google = config.Google{ClientID: gdocstest.ClientID, Account: googleAccount}
		if fn != nil {
			fn(c)
		}
	})
	d.secretsFor(config.GoogleSecretAccount(googleAccount)).Set(gdocstest.ClientSecret)
	d.secretsFor(config.GoogleTokenAccount(googleAccount)).Set(gdocstest.RefreshToken)
}

func (d *desk) setup() result {
	d.t.Helper()
	return d.runWith(invocation{typed: gdocstest.ClientID + "\n"}, "google", "setup")
}

func (d *desk) googleFolder() string { return filepath.Join(d.notes, gdocs.Folder) }

func (d *desk) googleFiles() []string {
	entries, _ := os.ReadDir(d.googleFolder())
	out := []string{}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// vaultValues are the secrets the google keyring holds, by account.
func (d *desk) vaultValues() map[string]string {
	out := map[string]string{}
	for account, s := range d.vault {
		if s.Value != "" {
			out[account] = s.Value
		}
	}
	return out
}

func gdoc(id, name, body string) gdocstest.Doc {
	return gdocstest.Doc{ID: id, Name: name, Modified: "2026-01-02T03:04:05.000Z", Body: body, Parents: []string{"root-id"}}
}

var (
	googleSharedKeys = []string{"version", "command", "action", "ok", "folder", "problems", "error"}
	googleSyncKeys   = append([]string{"listed", "exported", "unchanged", "removed", "failed", "dry_run", "pdfs"}, googleSharedKeys...)
	googleStatusKeys = append([]string{"account", "documents", "last_sync", "last_error", "pdfs"}, googleSharedKeys...)
)

func googleDoc(t *testing.T, stdout string, keys []string) map[string]any {
	t.Helper()
	doc, got := document(t, stdout)
	want := append([]string{}, keys...)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("keys %v\nwant %v", got, want)
	}
	if doc["version"] != 1.0 || doc["command"] != "google" {
		t.Fatalf("%v", doc)
	}
	if _, ok := doc["problems"].([]any); !ok {
		t.Fatalf("problems is not a list: %v", doc["problems"])
	}
	return doc
}

// noSecret fails when a run showed the client secret, the refresh token, or
// an access token.
func noSecret(t *testing.T, r result) {
	t.Helper()
	for _, s := range []string{gdocstest.ClientSecret, gdocstest.RefreshToken, "access-token", "GOCSPX", "1//"} {
		if strings.Contains(r.stdout, s) || strings.Contains(r.stderr, s) {
			t.Fatalf("the output holds %q:\n%s\n%s", s, r.stdout, r.stderr)
		}
	}
}

// --- 7.1 the commands ---

func TestGoogleDispatchAndHelp(t *testing.T) {
	if c, rest := dispatch([]string{"google", "sync", "--json"}); c != "google" || !reflect.DeepEqual(rest, []string{"sync", "--json"}) {
		t.Fatalf("%q %v", c, rest)
	}
	// A folder with that name is written ./google.
	for _, args := range [][]string{{"./google"}, {"Google"}, {"notes", "google"}, {"--setup", "google"}} {
		if c, _ := dispatch(args); c != "" {
			t.Fatalf("%q is the command %q", args, c)
		}
	}
	d, srv := newGoogleDesk(t)
	for _, args := range [][]string{{"google", "--help"}, {"google", "help"}, {"google", "sync", "-h"}, {"google", "setup", "--help"}} {
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		for _, want := range []string{"idxr google setup", "idxr google sync", "idxr google status", "--workspace", "--dry-run", "--json",
			"drive.readonly", "Desktop app", "External", "production", "seven days", "Workspace administrator", ".idxr-google.db",
			"IDXR_FOLDER", "Exit status"} {
			if !strings.Contains(r.stderr, want) {
				t.Errorf("%q: the help lacks %q", args, want)
			}
		}
		if r.stdout != "" {
			t.Errorf("%q wrote to standard output", args)
		}
	}
	if len(srv.Requests()) != 0 {
		t.Fatal("help talked to Google")
	}
}

func TestGoogleUsageErrors(t *testing.T) {
	d, srv := newGoogleDesk(t)
	d.grant(nil)
	saved, _ := os.ReadFile(d.cfgPath)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"google"}, "Give a subcommand"},
		{[]string{"google", "fetch"}, "Unknown subcommand"},
		{[]string{"google", "sync", "--folder", d.notes}, "--folder is not used with google"},
		{[]string{"google", "status", "--folder", d.notes}, "--folder is not used with google"},
		{[]string{"google", "sync", d.notes}, "sync takes no argument"},
		{[]string{"google", "status", "extra"}, "status takes no argument"},
		{[]string{"google", "status", "--dry-run"}, "--dry-run is only used with sync"},
		{[]string{"google", "sync", "--workspace", " "}, "--workspace is empty"},
		{[]string{"google", "sync", "--bogus"}, "bogus"},
		{[]string{"google", "setup", "--workspace", "default"}, "setup takes no flag"},
		{[]string{"google", "setup", "--json"}, "setup takes no flag"},
		{[]string{"google", "setup", "--dry-run"}, "setup takes no flag"},
		{[]string{"google", "setup", "--no-pdfs"}, "setup takes no flag"},
		{[]string{"google", "status", "--no-pdfs"}, "--no-pdfs is only used with sync"},
		{[]string{"google", "setup", "extra"}, "setup takes no argument"},
	} {
		for _, json := range []bool{false, true} {
			args := tc.args
			if json && !reflect.DeepEqual(args, []string{"google", "setup", "--json"}) {
				args = append(append([]string{}, args...), "--json")
			}
			r := d.runWith(invocation{typed: gdocstest.ClientID + "\n"}, args...)
			wantStatus(t, r, exitUsage)
			if !strings.Contains(r.stderr, tc.want) || !strings.Contains(r.stderr, "idxr google --help") {
				t.Errorf("%q: %s", args, r.stderr)
			}
			if wantsJSON(args) {
				keys := googleSharedKeys
				switch {
				case tc.want == "bogus":
					// The flags were not read, so the action is not known.
				case len(args) > 1 && args[1] == "sync":
					keys = googleSyncKeys
				case len(args) > 1 && args[1] == "status":
					keys = googleStatusKeys
				}
				if doc := googleDoc(t, r.stdout, keys); doc["ok"] != false || !strings.Contains(doc["error"].(string), tc.want) {
					t.Errorf("%q: %v", args, doc)
				}
			} else if r.stdout != "" {
				t.Errorf("%q wrote %q", args, r.stdout)
			}
		}
	}
	// Nothing ran: no request, no folder, and the setup is as it was.
	if len(srv.Requests()) != 0 || exists(d.googleFolder()) {
		t.Fatal("a usage error did something")
	}
	if now, _ := os.ReadFile(d.cfgPath); string(now) != string(saved) {
		t.Fatal("the configuration changed")
	}
	if got := d.vaultValues(); len(got) != 2 {
		t.Fatalf("the keyring changed: %v", got)
	}
}

func TestGoogleSetupNeedsATerminal(t *testing.T) {
	d, srv := newGoogleDesk(t)
	d.configure(nil)
	r := d.runWith(invocation{stdin: strings.NewReader(gdocstest.ClientID + "\n")}, "google", "setup")
	wantStatus(t, r, exitUsage)
	if !strings.Contains(r.stderr, "The consent needs a terminal") || r.stdout != "" {
		t.Fatalf("%s", r.stderr)
	}
	if len(srv.Requests()) != 0 || len(d.vaultValues()) != 0 {
		t.Fatal("setup without a terminal did something")
	}
	// sync and status need none.
	d.grant(nil)
	for _, args := range [][]string{{"google", "sync"}, {"google", "status"}, {"google", "sync", "--dry-run"}} {
		wantStatus(t, d.runWith(invocation{stdin: strings.NewReader("")}, args...), exitOK)
	}
}

func TestGoogleBeforeSetup(t *testing.T) {
	d, srv := newGoogleDesk(t)
	d.configure(nil)
	for _, args := range [][]string{{"google", "sync"}, {"google", "status"}, {"google", "sync", "--dry-run"}} {
		r := d.run(args...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "idxr google setup") || r.stdout != "" {
			t.Fatalf("%q: %s", args, r.stderr)
		}
	}
	r := d.run("google", "status", "--json")
	wantStatus(t, r, exitFailure)
	if doc := googleDoc(t, r.stdout, googleStatusKeys); doc["ok"] != false || !strings.Contains(doc["error"].(string), "idxr google setup") {
		t.Fatalf("%v", doc)
	}

	// The public values alone do not complete the setup.
	r = d.run("config", "set", "--google-client-id", gdocstest.ClientID, "--google-account", googleAccount)
	wantStatus(t, r, exitOK)
	cfg, _, err := config.Load(d.cfgPath)
	if err != nil || cfg.Google.ClientID != gdocstest.ClientID || cfg.Google.Account != googleAccount {
		t.Fatalf("%+v %v", cfg.Google, err)
	}
	r = d.run("google", "sync")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "idxr google setup") || !strings.Contains(r.stderr, "does not complete it") {
		t.Fatalf("%s", r.stderr)
	}
	// Status needs no grant: it reads the state, and there is none.
	wantStatus(t, d.run("google", "status"), exitOK)
	if len(srv.Requests()) != 0 || exists(d.googleFolder()) {
		t.Fatal("a run before setup did something")
	}

	// A machine whose keyring is away says so.
	d.noKeyring = true
	r = d.run("google", "sync")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "keyring") {
		t.Fatalf("%s", r.stderr)
	}
	d.noKeyring = false

	// No configuration file at all: the refusal names both setup steps.
	if err := os.Remove(d.cfgPath); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"google", "sync"}, {"google", "status"}} {
		r := d.run(args...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "idxr google setup") || !strings.Contains(r.stderr, "idxr --setup") {
			t.Fatalf("%q: %s", args, r.stderr)
		}
	}
}

// --- 2.1, 2.2 setup ---

// Setup applies the same environment overlay as sync and status, so a
// variable that forces another value is refused rather than stored, which
// would send the next sync looking for a grant that does not exist.
func TestGoogleSetupRefusesAnEnvironmentOverride(t *testing.T) {
	want := config.Google{ClientID: gdocstest.ClientID, Account: googleAccount}
	for _, tc := range []struct{ env, value string }{
		{"IDXR_GOOGLE_ACCOUNT", "other@example.com"},
		{"IDXR_GOOGLE_CLIENT_ID", "other-123.apps.googleusercontent.com"},
	} {
		t.Run(tc.env, func(t *testing.T) {
			d, _ := newGoogleDesk(t)
			d.configure(func(c *config.Config) { c.Google = want })
			d.environ[tc.env] = tc.value
			r := d.setup()
			wantStatus(t, r, exitFailure)
			if !strings.Contains(r.stderr, tc.env) || !strings.Contains(r.stderr, "Nothing was stored") {
				t.Fatalf("%s", r.stderr)
			}
			if len(d.vaultValues()) != 0 {
				t.Fatal("a secret was stored")
			}
			cfg, _, err := config.Load(d.cfgPath)
			if err != nil || cfg.Google != want {
				t.Fatalf("%+v %v", cfg.Google, err)
			}
		})
	}
}

// googleFailure names the command that failed. A status run must not say a
// sync stopped.
func TestGoogleFailureNamesTheCommand(t *testing.T) {
	if got := googleFailure("status", errors.New("boom")); !strings.Contains(got, "The google status stopped") || strings.Contains(got, "sync") {
		t.Fatalf("%q", got)
	}
	if got := googleFailure("sync", errors.New("boom")); !strings.Contains(got, "The google sync stopped") {
		t.Fatalf("%q", got)
	}
}

func TestGoogleSetup(t *testing.T) {
	d, srv := newGoogleDesk(t)
	d.configure(nil)
	r := d.setup()
	wantStatus(t, r, exitOK)
	noSecret(t, r)
	if r.stdout != "Google Docs is set up for person@gmail.com. The client secret and the refresh token are in the keyring. Run idxr google sync next.\n" {
		t.Fatalf("%q", r.stdout)
	}
	// The warning, before the client is asked for.
	warning, _, found := strings.Cut(r.stderr, "OAuth client ID: ")
	if !found {
		t.Fatalf("no prompt: %s", r.stderr)
	}
	for _, want := range []string{"External app published to production", "Desktop app", "unverified app", "restricted scope",
		"restricted-scope policy", "Testing", "seven days", "can read all of your Drive", "personal Google account",
		"Workspace\n    administrator may block", "ships no client"} {
		if !strings.Contains(warning, want) {
			t.Errorf("the warning lacks %q", want)
		}
	}
	// The address is always printed.
	if !strings.Contains(r.stderr, "  "+srv.URL+"/auth?") || !strings.Contains(r.stderr, "A browser was opened") {
		t.Errorf("the address was not shown: %s", r.stderr)
	}
	// The secrets are in the keyring, under idxr's own account names.
	want := map[string]string{
		"google-client-secret:person@gmail.com": gdocstest.ClientSecret,
		"google-refresh-token:person@gmail.com": gdocstest.RefreshToken,
	}
	if got := d.vaultValues(); !reflect.DeepEqual(got, want) {
		t.Fatalf("keyring %v", got)
	}
	if d.secrets.Value != "" {
		t.Fatal("the API key entry was written")
	}
	// The public values are in the file, the secrets are not, and the file
	// is 0600.
	data, err := os.ReadFile(d.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"client_id": "`+gdocstest.ClientID+`"`) || !strings.Contains(string(data), `"account": "person@gmail.com"`) {
		t.Fatalf("the file lacks the public values:\n%s", data)
	}
	for _, s := range []string{gdocstest.ClientSecret, gdocstest.RefreshToken, "access-token", "refresh", "secret"} {
		if strings.Contains(string(data), s) {
			t.Fatalf("the file holds %q:\n%s", s, data)
		}
	}
	if info, _ := os.Stat(d.cfgPath); info.Mode().Perm() != 0o600 {
		t.Fatalf("the file has mode %o", info.Mode().Perm())
	}
	// Setup made no folder and synced nothing.
	if exists(d.googleFolder()) || srv.Count("/files") != 0 {
		t.Fatal("setup synced")
	}

	// The next read uses them: a sync runs.
	srv.Put(gdoc("a", "Alpha", "one"))
	wantStatus(t, d.run("google", "sync"), exitOK)

	// A second setup asks for consent again and stores the new token. The
	// client ID that is set is offered, and Enter keeps it.
	srv.Refresh = "1//second-refresh-token"
	r = d.runWith(invocation{typed: "\n"}, "google", "setup")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stderr, "OAuth client ID ["+gdocstest.ClientID+"]: ") || srv.AuthQuery().Get("prompt") != "consent" {
		t.Fatalf("%s", r.stderr)
	}
	if got := d.vaultValues()["google-refresh-token:person@gmail.com"]; got != "1//second-refresh-token" {
		t.Fatalf("the refresh token is %q", got)
	}
	if strings.Contains(r.stdout+r.stderr, "second-refresh-token") {
		t.Fatal("the new token was shown")
	}
}

// The operating system cannot start a browser: the address is printed, the
// listener stays open, and the consent given at that address completes.
func TestGoogleSetupWhenNoBrowserOpens(t *testing.T) {
	d, srv := newGoogleDesk(t)
	d.configure(nil)
	browser := srv.Browser()
	d.googleOpen = func(target string) error {
		// The person opens the printed address a moment later.
		time.AfterFunc(50*time.Millisecond, func() { browser(target) })
		return errors.New("exec: \"xdg-open\": executable file not found in $PATH")
	}
	r := d.setup()
	wantStatus(t, r, exitOK)
	noSecret(t, r)
	if !strings.Contains(r.stderr, "No browser could be opened here. Open this address in a browser, on this machine or another") ||
		!strings.Contains(r.stderr, "  "+srv.URL+"/auth?") || !strings.Contains(r.stderr, "paste the address it ends on") {
		t.Fatalf("%s", r.stderr)
	}
	if len(d.vaultValues()) != 2 {
		t.Fatalf("keyring %v", d.vaultValues())
	}
}

func TestGoogleSetupForAnotherAccount(t *testing.T) {
	d, srv := newGoogleDesk(t)
	d.configure(nil)
	wantStatus(t, d.setup(), exitOK)
	// A Google Workspace account: the administrator caveat is said, and the
	// grant of the account that was set up before is not left behind.
	srv.Email = "Person@Corp.Example"
	r := d.setup()
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stderr, "Google Workspace account, an administrator may block the app") {
		t.Fatalf("%s", r.stderr)
	}
	want := map[string]string{
		"google-client-secret:person@corp.example": gdocstest.ClientSecret,
		"google-refresh-token:person@corp.example": gdocstest.RefreshToken,
	}
	if got := d.vaultValues(); !reflect.DeepEqual(got, want) {
		t.Fatalf("keyring %v", got)
	}
	cfg, _, _ := config.Load(d.cfgPath)
	if cfg.Google.Account != "Person@Corp.Example" {
		t.Fatalf("account %q", cfg.Google.Account)
	}
	// A personal account gets no such line.
	srv.Email = "someone@googlemail.com"
	r = d.setup()
	wantStatus(t, r, exitOK)
	if strings.Contains(r.stderr, "an administrator may block the app, and the sync") {
		t.Fatalf("%s", r.stderr)
	}
}

func TestGoogleSetupThatStoresNothing(t *testing.T) {
	for _, tc := range []struct {
		name   string
		arm    func(d *desk, srv *gdocstest.Server)
		typed  string
		status int
		want   string
	}{
		{"the consent is refused", func(d *desk, s *gdocstest.Server) { s.Deny = true }, "", exitFailure, "The consent was refused. Nothing was stored."},
		{"a mismatched state", func(d *desk, s *gdocstest.Server) {
			s.WrongState = true
			d.googleConsentTimeout = 300 * time.Millisecond
		},
			"", exitFailure, "no consent arrived"},
		{"no account email", func(d *desk, s *gdocstest.Server) { s.Email = "" }, "", exitFailure, "Google returned no email address"},
		{"an account that is not an address", func(d *desk, s *gdocstest.Server) { s.Email = "Person <a@example.com>" }, "", exitFailure,
			"not an email address"},
		{"no refresh token", func(d *desk, s *gdocstest.Server) { s.NoRefreshToken = true }, "", exitFailure, "no refresh token"},
		{"a wrong client secret", func(d *desk, s *gdocstest.Server) {
			d.readPassword = func() (string, error) { return "GOCSPX-wrong-SECRET-value", nil }
		}, "", exitFailure, "Google refused the client or the code (invalid_client)"},
		{"a token endpoint that fails", func(d *desk, s *gdocstest.Server) {
			s.Before = func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path == "/token" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(500)
					fmt.Fprintf(w, `{"error":"server_error","error_description":"saw %s"}`, r.PostForm.Get("client_secret"))
					return true
				}
				return false
			}
		}, "", exitFailure, "server_error"},
		{"no client ID", nil, "\n", exitFailure, "No client ID was given"},
		{"a malformed client ID", nil, "my-client\n", exitFailure, "is not an OAuth client ID"},
		{"no client secret", func(d *desk, s *gdocstest.Server) { d.readPassword = func() (string, error) { return "  ", nil } }, "",
			exitFailure, "No client secret was given"},
		{"no keyring", func(d *desk, s *gdocstest.Server) { d.noKeyring = true }, "", exitFailure, "no operating system keyring"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, srv := newGoogleDesk(t)
			d.configure(nil)
			if tc.arm != nil {
				tc.arm(d, srv)
			}
			typed := tc.typed
			if typed == "" {
				typed = gdocstest.ClientID + "\n"
			}
			saved, _ := os.ReadFile(d.cfgPath)
			r := d.runWith(invocation{typed: typed}, "google", "setup")
			wantStatus(t, r, tc.status)
			noSecret(t, r)
			if !strings.Contains(r.stderr, tc.want) || !strings.Contains(r.stderr, "Nothing was stored") || r.stdout != "" {
				t.Fatalf("%s", r.stderr)
			}
			if got := d.vaultValues(); len(got) != 0 {
				t.Fatalf("the keyring holds %v", got)
			}
			if now, _ := os.ReadFile(d.cfgPath); string(now) != string(saved) {
				t.Fatal("the configuration changed")
			}
		})
	}
}

// A setup that fails leaves an earlier setup exactly as it was.
func TestGoogleSetupFailureKeepsTheEarlierGrant(t *testing.T) {
	d, srv := newGoogleDesk(t)
	d.grant(nil)
	saved, _ := os.ReadFile(d.cfgPath)
	before := d.vaultValues()
	srv.Deny = true
	wantStatus(t, d.setup(), exitFailure)
	// The configuration file cannot be replaced: its directory is read-only.
	srv.Deny = false
	srv.Refresh = "1//would-be-new"
	dir := filepath.Dir(d.cfgPath)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if os.Geteuid() != 0 {
		r := d.setup()
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "The configuration was not written") {
			t.Fatalf("%s", r.stderr)
		}
	}
	os.Chmod(dir, 0o700)
	if got := d.vaultValues(); !reflect.DeepEqual(got, before) {
		t.Fatalf("the keyring changed: %v", got)
	}
	if now, _ := os.ReadFile(d.cfgPath); string(now) != string(saved) {
		t.Fatal("the configuration changed")
	}
}

func TestGoogleSetupInterrupted(t *testing.T) {
	d, _ := newGoogleDesk(t)
	d.configure(nil)
	ctx, cancel := context.WithCancel(context.Background())
	d.googleOpen = func(string) error { cancel(); return nil }
	r := d.runWith(invocation{ctx: ctx, signal: 15, typed: gdocstest.ClientID + "\n"}, "google", "setup")
	wantStatus(t, r, 143)
	if !strings.Contains(r.stderr, "Nothing was stored") || len(d.vaultValues()) != 0 {
		t.Fatalf("%s", r.stderr)
	}
}

// --- 7.1 sync and status ---

func TestGoogleSyncAndStatus(t *testing.T) {
	d, srv := newGoogleDesk(t)
	d.grant(nil)
	folder := d.googleFolder()
	pdfFolder := filepath.Join(d.notes, gdocs.PDFFolder)

	// Status before the first sync: zero counts, nothing created.
	before := tree(t, d.notes)
	r := d.run("google", "status")
	wantStatus(t, r, exitOK)
	want := "account     person@gmail.com\nfolder      " + folder + "\ndocuments   0\nlast sync   never; run idxr google sync\nlast error  none\n" +
		"pdf folder  " + pdfFolder + "\npdfs        0\npdf sync    never; run idxr google sync\npdf error   none\n"
	if r.stdout != want || r.stderr != "" {
		t.Fatalf("%q\n%q", r.stdout, r.stderr)
	}
	r = d.run("google", "status", "--json")
	wantStatus(t, r, exitOK)
	doc := googleDoc(t, r.stdout, googleStatusKeys)
	if doc["action"] != "status" || doc["ok"] != true || doc["account"] != googleAccount || doc["documents"] != 0.0 ||
		doc["last_sync"] != "" || doc["last_error"] != "" || doc["folder"] != folder || doc["error"] != "" ||
		!reflect.DeepEqual(doc["pdfs"], map[string]any{"count": 0.0, "last_sync": "", "last_error": ""}) {
		t.Fatalf("%v", doc)
	}
	if tree(t, d.notes) != before || len(srv.Requests()) != 0 {
		t.Fatal("status created something or talked to Google")
	}

	srv.Put(gdoc("a", "Alpha", "The alpha text."))
	srv.Put(gdoc("b", "Beta", "The beta text."))

	// A dry run reports and writes nothing.
	r = d.run("google", "sync", "--dry-run")
	wantStatus(t, r, exitOK)
	if r.stdout != "Dry run for "+folder+": 2 documents would be added, 0 updated, and 0 removed; 2 listed, 0 unchanged, 0 failed. Nothing was written.\n"+
		"Dry run for "+pdfFolder+": 0 PDFs would be added, 0 updated, and 0 removed; 0 listed, 0 unchanged, 0 failed. Nothing was written.\n" {
		t.Fatalf("%q", r.stdout)
	}
	if !strings.Contains(r.stderr, "idxr: checking "+folder) || tree(t, d.notes) != before {
		t.Fatalf("the dry run wrote: %s", r.stderr)
	}
	r = d.run("google", "sync", "--dry-run", "--json")
	wantStatus(t, r, exitOK)
	doc = googleDoc(t, r.stdout, googleSyncKeys)
	if doc["dry_run"] != true || doc["listed"] != 2.0 || doc["exported"] != 2.0 || doc["ok"] != true || tree(t, d.notes) != before {
		t.Fatalf("%v", doc)
	}

	// The sync: the summary on standard output, progress on standard error.
	r = d.run("google", "sync")
	wantStatus(t, r, exitOK)
	noSecret(t, r)
	if r.stdout != "Synced the Google Docs of person@gmail.com into "+folder+": 2 listed, 2 exported, 0 unchanged, 0 removed, 0 failed.\n"+
		"Synced the Drive PDFs of person@gmail.com into "+pdfFolder+": 0 listed, 0 downloaded, 0 unchanged, 0 removed, 0 failed.\n" {
		t.Fatalf("%q", r.stdout)
	}
	for _, want := range []string{"idxr: syncing " + folder, "idxr: exporting 1 of 2: Alpha", "idxr: exporting 2 of 2: Beta"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("standard error lacks %q: %s", want, r.stderr)
		}
	}
	if got := d.googleFiles(); len(got) != 2 || !strings.HasPrefix(got[0], "alpha-") || !strings.HasPrefix(got[1], "beta-") {
		t.Fatalf("files %v", got)
	}
	// The only change in the indexed folder is the two managed folders.
	entries, _ := os.ReadDir(d.notes)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !reflect.DeepEqual(names, []string{"Drive PDFs", "Google Docs", "garden.md", "pricing.md", "scan.pdf"}) {
		t.Fatalf("the folder holds %v", names)
	}

	// In JSON mode standard output is the document alone.
	srv.Put(gdoc("c", "Gamma", "The gamma text."))
	srv.Remove("b")
	r = d.run("google", "sync", "--json")
	wantStatus(t, r, exitOK)
	doc = googleDoc(t, r.stdout, googleSyncKeys)
	if doc["action"] != "sync" || doc["ok"] != true || doc["listed"] != 2.0 || doc["exported"] != 1.0 || doc["unchanged"] != 1.0 ||
		doc["removed"] != 1.0 || doc["failed"] != 0.0 || doc["dry_run"] != false || doc["folder"] != folder || doc["error"] != "" {
		t.Fatalf("%v", doc)
	}
	if !strings.Contains(r.stderr, "exporting 2 of 2: Gamma") {
		t.Fatalf("%s", r.stderr)
	}

	// Status after a sync.
	r = d.run("google", "status")
	wantStatus(t, r, exitOK)
	for _, want := range []string{"account     person@gmail.com\n", "documents   2\n", "last sync   20", "last error  none\n"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("status lacks %q:\n%s", want, r.stdout)
		}
	}
	// A failed document is in the report, the status, and the state, and
	// the command still completes.
	srv.Lock(func() { srv.Docs["a"].Modified = "2026-06-06T00:00:00.000Z" })
	srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Path == "/drive/v3/files/a/export" {
			gdocstest.Error(w, 403, "exportSizeLimitExceeded", "This file is too large to be exported.")
			return true
		}
		return false
	}
	r = d.run("google", "sync", "--json")
	wantStatus(t, r, exitOK)
	doc = googleDoc(t, r.stdout, googleSyncKeys)
	problems := doc["problems"].([]any)
	if doc["failed"] != 1.0 || doc["ok"] != true || len(problems) != 1 || !strings.Contains(problems[0].(string), "Alpha: it is over the export size ceiling") {
		t.Fatalf("%v", doc)
	}
	if !strings.Contains(r.stderr, "idxr: Alpha: it is over the export size ceiling") {
		t.Fatalf("%s", r.stderr)
	}
	r = d.run("google", "status", "--json")
	wantStatus(t, r, exitOK)
	doc = googleDoc(t, r.stdout, googleStatusKeys)
	if doc["documents"] != 2.0 || !strings.Contains(doc["last_error"].(string), "Alpha") || len(doc["last_sync"].(string)) != 20 {
		t.Fatalf("%v", doc)
	}
}

func TestGoogleFailures(t *testing.T) {
	d, srv := newGoogleDesk(t)
	d.grant(nil)
	srv.Put(gdoc("a", "Alpha", "one"))
	wantStatus(t, d.run("google", "sync"), exitOK)
	files := d.googleFiles()

	// Another run holds the lock. The PDF pass still runs, and its summary
	// is shown; the command fails.
	if unlock := holdWebLock(t, filepath.Join(d.googleFolder(), ".idxr-google.lock")); unlock != nil {
		r := d.run("google", "sync")
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "Another google sync is writing this folder") || !strings.HasPrefix(r.stdout, "Synced the Drive PDFs of") ||
			strings.Count(r.stdout, "\n") != 1 {
			t.Fatalf("%q %s", r.stdout, r.stderr)
		}
		r = d.run("google", "sync", "--no-pdfs")
		wantStatus(t, r, exitFailure)
		if r.stdout != "" {
			t.Fatalf("%q", r.stdout)
		}
		r = d.run("google", "sync", "--json")
		wantStatus(t, r, exitFailure)
		if doc := googleDoc(t, r.stdout, googleSyncKeys); doc["ok"] != false || !strings.Contains(doc["error"].(string), "Another google sync is writing") {
			t.Fatalf("%v", doc)
		}
		wantStatus(t, d.run("google", "status"), exitOK)
		unlock()
	}

	// An unknown workspace.
	for _, args := range [][]string{{"google", "sync", "--workspace", "nope"}, {"google", "status", "--workspace", "nope"}} {
		r := d.run(args...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "idxr workspace list") {
			t.Fatalf("%q: %s", args, r.stderr)
		}
	}

	// The refresh token is refused: the run stops, names setup, shows no
	// token, and removes nothing.
	srv.Refresh = "revoked"
	srv.Remove("a")
	r := d.run("google", "sync")
	wantStatus(t, r, exitFailure)
	noSecret(t, r)
	if !strings.Contains(r.stderr, "Google refused the stored grant (invalid_grant). Run idxr google setup") || r.stdout != "" {
		t.Fatalf("%s", r.stderr)
	}
	if !reflect.DeepEqual(d.googleFiles(), files) {
		t.Fatal("a refused grant removed a file")
	}
	srv.Refresh = gdocstest.RefreshToken

	// The listing fails: exit 1, nothing removed.
	srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Path == "/drive/v3/files" {
			gdocstest.Error(w, 403, "accessNotConfigured", "Google Drive API has not been used in project 1234 before or it is disabled.")
			return true
		}
		return false
	}
	r = d.run("google", "sync")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "The google sync stopped: the Drive listing failed, so nothing was changed") ||
		!strings.Contains(r.stderr, "accessNotConfigured") || !reflect.DeepEqual(d.googleFiles(), files) {
		t.Fatalf("%s", r.stderr)
	}
	srv.Before = nil

	// A damaged state: status says what the next sync does, and the sync
	// does it and shows no token.
	if err := os.WriteFile(filepath.Join(d.googleFolder(), gdocs.StateFile), []byte("garbage "+gdocstest.RefreshToken), 0o600); err != nil {
		t.Fatal(err)
	}
	r = d.run("google", "status")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "The google state is damaged") || !strings.Contains(r.stderr, "moves it aside") {
		t.Fatalf("%s", r.stderr)
	}
	noSecret(t, r)
	r = d.run("google", "sync")
	wantStatus(t, r, exitOK)
	noSecret(t, r)
	if !strings.Contains(r.stderr, "could not be read and was moved to .idxr-google.db.damaged-") || !reflect.DeepEqual(d.googleFiles(), files) {
		t.Fatalf("%s %v", r.stderr, d.googleFiles())
	}

	// The folder is a link: refused, nothing written.
	os.RemoveAll(d.googleFolder())
	outside := filepath.Join(d.base, "outside")
	os.Mkdir(outside, 0o700)
	if err := os.Symlink(outside, d.googleFolder()); err == nil {
		srv.Put(gdoc("a", "Alpha", "one"))
		r = d.run("google", "sync")
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "is not a folder") {
			t.Fatalf("%s", r.stderr)
		}
		if entries, _ := os.ReadDir(outside); len(entries) != 0 {
			t.Fatal("written through the link")
		}
	}
}

// google sends no note to a model, so a remote model that nobody confirmed
// does not stop it, and it opens no index and no model.
func TestGoogleRunsWithAnUnconfirmedRemoteModel(t *testing.T) {
	d, gsrv := newGoogleDesk(t)
	srv := llmtest.NewServer()
	defer srv.Close()
	srv.Key = "sk-test"
	d.environ[llm.KeyEnvVar] = "sk-test"
	d.grant(remoteChat(srv))
	gsrv.Put(gdoc("a", "Alpha", "one"))
	if r := d.run("index"); r.status != exitFailure || !strings.Contains(r.stderr, "has not been confirmed here") {
		t.Fatalf("index: %d %s", r.status, r.stderr)
	}
	cacheBefore := tree(t, d.cache)
	saved, _ := os.ReadFile(d.cfgPath)
	for _, args := range [][]string{{"google", "sync", "--dry-run"}, {"google", "sync"}, {"google", "status"}} {
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		if strings.Contains(r.stderr, "has not been confirmed") {
			t.Fatalf("%q: %s", args, r.stderr)
		}
	}
	if after := tree(t, d.cache); after != cacheBefore || exists(d.cache) {
		t.Fatalf("the cache changed:\n%s", after)
	}
	if exists(filepath.Join(d.base, "state")) {
		t.Fatal("the state directory was made")
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d requests went to the model", n)
	}
	if now, _ := os.ReadFile(d.cfgPath); string(now) != string(saved) {
		t.Fatal("sync changed the configuration file")
	}
	for _, q := range gsrv.Requests() {
		if strings.Contains(q.Auth+q.Query.Encode()+q.Form.Encode(), "sk-test") {
			t.Fatal("the API key went to Google")
		}
	}
}

func TestGoogleUsesTheSelectedWorkspace(t *testing.T) {
	d, srv := newGoogleDesk(t)
	second := filepath.Join(d.base, "home", "second")
	other := filepath.Join(d.base, "home", "other")
	for _, dir := range []string{second, other} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	d.grant(func(c *config.Config) {
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: "second", Folder: second})
	})
	srv.Put(gdoc("a", "Alpha", "one"))
	// IDXR_FOLDER is ignored: the documents go to the workspace's folder.
	d.environ["IDXR_FOLDER"] = other
	r := d.run("google", "sync", "--workspace", "second")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, filepath.Join(second, "Google Docs")) {
		t.Fatalf("%q", r.stdout)
	}
	if exists(filepath.Join(other, "Google Docs")) || exists(d.googleFolder()) || !exists(filepath.Join(second, "Google Docs")) {
		t.Fatal("the documents went to another folder")
	}
	d.environ["IDXR_WORKSPACE"] = "second"
	r = d.run("google", "status")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "documents   1\n") {
		t.Fatalf("%q", r.stdout)
	}
	// The flag wins over the variable; the active workspace has nothing.
	r = d.run("google", "status", "--workspace", config.DefaultWorkspace)
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "documents   0\n") {
		t.Fatalf("%q", r.stdout)
	}
	cfg, _, _ := config.Load(d.cfgPath)
	if cfg.Active != config.DefaultWorkspace {
		t.Fatalf("active %q", cfg.Active)
	}
}

func TestGoogleInterrupted(t *testing.T) {
	d, srv := newGoogleDesk(t)
	d.grant(nil)
	srv.Put(gdoc("a", "Alpha", "one"))
	srv.Put(gdoc("b", "Beta", "two"))
	ctx, cancel := context.WithCancel(context.Background())
	srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Path == "/drive/v3/files/b/export" {
			cancel()
		}
		return false
	}
	r := d.runWith(invocation{ctx: ctx, signal: 2}, "google", "sync", "--json")
	wantStatus(t, r, 130)
	if doc := googleDoc(t, r.stdout, googleSyncKeys); doc["ok"] != false || !strings.Contains(doc["error"].(string), "was interrupted") {
		t.Fatalf("%v", doc)
	}
}

func TestGoogleOutputIsSafeForATerminal(t *testing.T) {
	d, srv := newGoogleDesk(t)
	d.grant(nil)
	const evil = "\x1b[2J\x1b]0;pwned\x07\u009b2J\u202egnp.exe\u202c\r\nidxr: forged line"
	srv.Folders["f"] = gdocstest.Folder{Name: "F" + evil, Parents: []string{"root-id"}}
	bad := gdoc("a", "Alpha"+evil, "body"+evil)
	bad.Parents = []string{"f"}
	srv.Put(bad)
	srv.Put(gdoc("b", "Beta"+evil, "x"))
	// PDFs with the same names: one is written, one fails with a hostile
	// answer, and a file of the person's own is in the way of a third.
	evilPDF := gdocstest.PDF("pa", "Paper"+evil+".pdf", "%PDF"+evil)
	evilPDF.Parents = []string{"f"}
	srv.Put(evilPDF)
	srv.Put(gdocstest.PDF("pb", "Broken"+evil+".pdf", "%PDF b"))
	srv.Put(gdocstest.PDF("pc", "Blocked"+evil+".pdf", "%PDF c"))
	os.MkdirAll(filepath.Join(d.notes, gdocs.PDFFolder), 0o700)
	os.WriteFile(filepath.Join(d.notes, gdocs.PDFFolder, gdocs.PDFFileName("Blocked"+evil+".pdf", "pc")), []byte("mine"), 0o600)
	os.WriteFile(filepath.Join(d.notes, gdocs.PDFFolder, "mine\x1b[2J\nidxr: forged.pdf"), []byte("x"), 0o600)
	srv.Before = func(w http.ResponseWriter, q *http.Request) bool {
		if q.URL.Path == "/drive/v3/files/b/export" || (q.URL.Path == "/drive/v3/files/pb" && q.URL.Query().Get("alt") == "media") {
			gdocstest.Error(w, 403, "nope"+evil, "refused"+evil)
			return true
		}
		return false
	}
	// A file of the person's own with a hostile name.
	os.MkdirAll(d.googleFolder(), 0o700)
	os.WriteFile(filepath.Join(d.googleFolder(), "mine\x1b[2J\nidxr: forged.md"), []byte("x"), 0o600)
	for _, args := range [][]string{{"google", "sync", "--dry-run"}, {"google", "sync"}, {"google", "sync", "--json"}, {"google", "status"},
		{"google", "status", "--json"}, {"google", "bogus" + evil}, {"google", "sync", "--workspace", "w" + evil}} {
		r := d.run(args...)
		for _, bad := range []string{"\x1b", "\x07", "\u009b", "\u202e", "\u202c", "\r", "\x7f"} {
			if strings.Contains(r.stdout, bad) || strings.Contains(r.stderr, bad) {
				t.Errorf("%q: the output holds %q:\n%q\n%q", args, bad, r.stdout, r.stderr)
			}
		}
		for _, line := range strings.Split(strings.TrimSuffix(r.stderr, "\n"), "\n") {
			if line != "" && !strings.HasPrefix(line, "idxr: ") {
				t.Errorf("%q: a line of standard error is not idxr's own: %q", args, line)
			}
			if strings.HasPrefix(line, "idxr: forged") {
				t.Errorf("%q: a forged line: %q", args, line)
			}
		}
		if wantsJSON(args) {
			document(t, r.stdout)
		} else if strings.Count(r.stdout, "\n") > 9 {
			t.Errorf("%q: standard output has too many lines: %q", args, r.stdout)
		}
	}
	// The file itself holds no escape sequence in its header.
	for _, f := range d.googleFiles() {
		if !strings.HasPrefix(f, "alpha-") {
			continue
		}
		data, _ := os.ReadFile(filepath.Join(d.googleFolder(), f))
		header, _, _ := strings.Cut(string(data), "\n\nbody")
		if strings.ContainsAny(header, "\x1b\x07\r") || strings.Contains(header, "\u202e") || strings.Count(header, "\n") != 4 {
			t.Fatalf("the header: %q", header)
		}
	}
}

// --- 7.2 indexing reads the documents and skips the hidden state ---

func TestIndexReadsTheDocumentsAndSkipsTheState(t *testing.T) {
	d, gsrv := newGoogleDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	srv.Answer = func([]llmtest.ChatMessage) []string { return []string{"On Rottnest Island ", "[1].\n"} }
	d.grant(localChat(srv))
	os.Remove(filepath.Join(d.notes, "scan.pdf"))
	gsrv.Put(gdoc("guide", "The Guide", "Quokkas live on Rottnest Island, off the coast of Western Australia."))
	gsrv.Put(gdoc("part", "A Part", "Wombats dig long burrows with their strong claws, and sleep in them through the day."))
	wantStatus(t, d.run("google", "sync"), exitOK)
	// A journal and a damaged copy, as an interrupted or repaired run
	// leaves them, and a temporary file.
	for _, name := range []string{".idxr-google.db-journal", ".idxr-google.db.damaged-20261210T090000Z", ".tmp-0123456789abcdef"} {
		if err := os.WriteFile(filepath.Join(d.googleFolder(), name), []byte("# Hidden\n\nnot a note\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hidden, _ := os.ReadDir(d.googleFolder())
	if len(hidden) != 7 { // two documents, the state, the lock, and the three above
		t.Fatalf("Google Docs holds %v", hidden)
	}
	before := tree(t, d.googleFolder())

	r := d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	// The two notes of the desk and the two documents; nothing hidden.
	if doc["total"] != 4.0 || doc["files"] != 4.0 || doc["indexed"] != 4.0 || len(doc["problems"].([]any)) != 0 {
		t.Fatalf("%v", doc)
	}
	_, file := index.Location(d.cache, d.notes)
	store, err := index.OpenReadOnly(file)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	files, err := store.Files()
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for p := range files {
		paths = append(paths, p)
		if strings.Contains(p, ".idxr-google") || strings.Contains(p, ".tmp-") || strings.HasPrefix(filepath.Base(p), ".") {
			t.Errorf("the index holds %s", p)
		}
	}
	sort.Strings(paths)
	if len(paths) != 4 || !strings.HasPrefix(paths[0], "Google Docs/a-part-") || !strings.HasPrefix(paths[1], "Google Docs/the-guide-") {
		t.Fatalf("indexed %v", paths)
	}
	// Indexing writes nothing in Google Docs.
	if after := tree(t, d.googleFolder()); after != before {
		t.Fatalf("indexing changed Google Docs:\n%s\n---\n%s", before, after)
	}
	// A question cites the document beside a note.
	r = d.run("ask", "where do quokkas live")
	if r.status != exitOK {
		t.Fatalf("ask: %d %s", r.status, r.stderr)
	}
	if !strings.HasPrefix(r.stdout, "On Rottnest Island [1].\n\n[1] Google Docs/the-guide-") {
		t.Fatalf("the answer does not cite the document: %s", r.stdout)
	}
}

// --- 7.3 the two managed folders ---

func TestAFolderWithBothManagedFoldersIsAccepted(t *testing.T) {
	s := newWebSite(t)
	s.page("/a", "A", "<p>Some words about a page.</p>")
	d, gsrv := newGoogleDesk(t)
	transportOf := newWebDesk(t)
	d.webTransport, d.webWait = transportOf.webTransport, transportOf.webWait
	d.grant(nil)
	gsrv.Put(gdoc("a", "Alpha", "one"))
	wantStatus(t, d.run("web", "add", s.url("/a")), exitOK)
	wantStatus(t, d.run("web", "sync"), exitOK)
	wantStatus(t, d.run("google", "sync", "--no-pdfs"), exitOK)
	// The indexed folder gained Web, Google Docs, and nothing else.
	entries, _ := os.ReadDir(d.notes)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !reflect.DeepEqual(names, []string{"Google Docs", "Web", "garden.md", "pricing.md", "scan.pdf"}) {
		t.Fatalf("the folder holds %v", names)
	}
	for _, args := range [][]string{{"config"}, {"index"}, {"web", "status"}, {"google", "status"}} {
		wantStatus(t, d.run(args...), exitOK)
	}
	// The PDF pass adds Drive PDFs and its hidden files, and nothing else.
	gsrv.Put(gdocstest.PDF("p", "Paper.pdf", "%PDF-1.4 a paper"))
	wantStatus(t, d.run("google", "sync"), exitOK)
	names = nil
	entries, _ = os.ReadDir(d.notes)
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !reflect.DeepEqual(names, []string{"Drive PDFs", "Google Docs", "Web", "garden.md", "pricing.md", "scan.pdf"}) {
		t.Fatalf("the folder holds %v", names)
	}
	inside, _ := os.ReadDir(filepath.Join(d.notes, gdocs.PDFFolder))
	var pdfNames []string
	for _, e := range inside {
		pdfNames = append(pdfNames, e.Name())
	}
	if !reflect.DeepEqual(pdfNames, []string{".idxr-drive-pdfs.db", ".idxr-drive-pdfs.lock", gdocs.PDFFileName("Paper.pdf", "p")}) {
		t.Fatalf("Drive PDFs holds %v", pdfNames)
	}
	for _, args := range [][]string{{"config"}, {"index"}, {"web", "status"}, {"google", "status"}} {
		wantStatus(t, d.run(args...), exitOK)
	}
}

// --- 1.1 the configuration ---

func TestConfigShowsAndWritesTheGoogleSettings(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	// Validation never reads the keyring.
	d.vault = nil
	r := d.run("config")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "google         not set; run idxr google setup\n") {
		t.Fatalf("%s", r.stdout)
	}
	r = d.run("config", "set", "--google-client-id", gdocstest.ClientID, "--google-account", "a@example.com")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "google         client ID "+gdocstest.ClientID+", account a@example.com\n") {
		t.Fatalf("%s", r.stdout)
	}
	r = d.run("config", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	g := doc["config"].(map[string]any)["google"].(map[string]any)
	if g["client_id"] != gdocstest.ClientID || g["account"] != "a@example.com" || len(g) != 2 {
		t.Fatalf("%v", g)
	}
	// The variables set the same values, and a flag wins.
	d.environ["IDXR_GOOGLE_CLIENT_ID"] = "other.apps.googleusercontent.com"
	d.environ["IDXR_GOOGLE_ACCOUNT"] = "b@example.com"
	r = d.run("config", "--google-account", "c@example.com")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "client ID other.apps.googleusercontent.com, account c@example.com") ||
		!strings.Contains(r.stdout, "IDXR_GOOGLE_CLIENT_ID, --google-account") {
		t.Fatalf("%s", r.stdout)
	}
	d.environ = map[string]string{}

	// Rejected values name the setting, and nothing is written.
	saved, _ := os.ReadFile(d.cfgPath)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--google-client-id", "my-client"}, "google.client_id"},
		{[]string{"--google-client-id", "x.apps.googleusercontent.com.evil.example"}, "google.client_id"},
		{[]string{"--google-account", "Person <a@example.com>"}, "google.account"},
		{[]string{"--google-account", "a@example.com, b@example.com"}, "google.account"},
		{[]string{"--google-account", ""}, "google.account is not set"},
		{[]string{"--google-client-id", ""}, "google.client_id is not set"},
	} {
		r := d.run(append([]string{"config", "set"}, tc.args...)...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, tc.want) {
			t.Errorf("%q: %s", tc.args, r.stderr)
		}
		if now, _ := os.ReadFile(d.cfgPath); string(now) != string(saved) {
			t.Fatalf("%q wrote the file", tc.args)
		}
	}
	// Both empty clears the account.
	r = d.run("config", "set", "--google-client-id", "", "--google-account", "")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "google         not set") {
		t.Fatalf("%s", r.stdout)
	}
}

// --- 8.1 the documentation ---

// The Google Docs section of the README is held to the program: the
// documents it shows have the keys the program writes, the lines it shows
// are the lines the program writes, and the commands run as written.
func TestReadmeGoogleSection(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(readme), "\n## Google Docs\n")
	if !found {
		t.Fatal("the README has no Google Docs section")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	shown := map[string]bool{}
	for _, line := range strings.Split(section, "\n") {
		if !strings.HasPrefix(line, `{"version"`) {
			continue
		}
		doc, keys := document(t, line+"\n")
		action, _ := doc["action"].(string)
		want := map[string][]string{"sync": googleSyncKeys, "status": googleStatusKeys}[action]
		if want == nil {
			t.Fatalf("the README shows a document of the action %q", action)
		}
		sorted := append([]string{}, want...)
		sort.Strings(sorted)
		if !reflect.DeepEqual(keys, sorted) {
			t.Errorf("%s: README %v\nprogram %v", action, keys, sorted)
		}
		shown[action] = true
	}
	if len(shown) != 2 {
		t.Fatalf("the README shows the documents of %v", shown)
	}
	// The lines the README shows are the ones the program writes.
	const folder = "/home/you/notes/Google Docs"
	const pdfFolder = "/home/you/notes/Drive PDFs"
	for _, want := range []string{
		googleSummary("you@gmail.com", folder, gdocs.Result{Listed: 12, Exported: 12, Added: 12}, false),
		googleSummary("you@gmail.com", folder, gdocs.Result{Listed: 12, Added: 1, Updated: 2, Removed: 1, Unchanged: 9}, true),
		"Google Docs is set up for you@gmail.com. The client secret and the refresh token are in the keyring. Run idxr google sync next.",
		"account     you@gmail.com\nfolder      " + folder + "\ndocuments   12\nlast sync   2026-12-13 09:05:12 +0000\nlast error  none\n" +
			"pdf folder  " + pdfFolder + "\npdfs        3\npdf sync    2026-12-13 09:05:14 +0000\npdf error   none\n",
		googleSummary("you@gmail.com", folder, gdocs.Result{Listed: 12, Exported: 12, Added: 12}, false) + "\n" +
			googlePDFSummary("you@gmail.com", pdfFolder, gdocs.PDFResult{Listed: 3, Downloaded: 3, Added: 3}, false),
		googleSummary("you@gmail.com", folder, gdocs.Result{Listed: 12, Added: 1, Updated: 2, Removed: 1, Unchanged: 9}, true) + "\n" +
			googlePDFSummary("you@gmail.com", pdfFolder, gdocs.PDFResult{Listed: 3, Added: 1, Downloaded: 1, Unchanged: 2}, true),
		"```markdown\n# Quarterly Plan\n\nDrive: https://docs.google.com/document/d/1AbCdEfGhIjKlMnOpQrStUvWxYz/edit?usp=drivesdk\n\n" +
			"Folder: My Drive / Plans / 2026\n\nThe text of the document, as Drive exports it.\n```",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("the Google Docs section does not show what the program writes:\n%s", want)
		}
	}
	for _, want := range []string{
		"idxr google setup", "idxr google sync", "idxr google status", "--dry-run", "--workspace NAME", "IDXR_FOLDER",
		".idxr-google.db", ".idxr-google.lock", ".idxr-google.db.damaged-<time>", "drive.readonly", "Desktop app", "**External**",
		"publish it to production", "unverified", "restricted-scope policy", "seven days", "read all of your Drive",
		"Google Workspace administrator may\n  block the app", "google-client-secret:<address>", "google-refresh-token:<address>",
		"`doc-…`", "My Drive", "first parent ID in sorted\norder", "10 MB", "`Retry-After`", "no file, no record, no folder, and no lock",
		"`idxr google --help`", "not a setup", "PKCE", "`state`",
		"### Drive PDFs", "`--no-pdfs`", ".idxr-drive-pdfs.db", ".idxr-drive-pdfs.lock", ".idxr-drive-pdfs.db.damaged-<time>",
		"256 MiB", "15 minutes", "`no_text`", "the sync does no OCR itself", "`idxr index`\ncan OCR the copied PDF", "SHA-256", "size and MD5", "**you own**", "PDFs shared with you",
		"The two passes are independent", "A refused grant stops both", "\"pdfs\":{", "`Drive PDFs/report-1a2b3c4d.pdf`",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("the Google Docs section lacks %q", want)
		}
	}
	// The README names both places where it says where idxr writes, the
	// storage table has the rows, and the command list has the command.
	for _, want := range []string{
		"The four places it writes inside a workspace are the `Web` folder of\n  `idxr web`, the `Google Docs` and `Drive PDFs` folders of `idxr google`,\n  and the `Database` folder of `idxr db`",
		"only `idxr web`, `idxr google`, and `idxr db` write inside a\n  workspace",
		"Three commands are the exception to both rules",
		"`web` is one of the three commands that write inside a folder idxr indexes",
		"The `Web` folder, the `Google Docs`\nfolder, the `Drive PDFs` folder, and the `Database` folder are the four\nplaces idxr writes inside a folder it indexes",
		"| Google Docs | `Google Docs` inside the workspace's folder",
		"| The record of the copied documents | `.idxr-google.db`",
		"| Drive PDFs | `Drive PDFs` inside the workspace's folder",
		"| The record of the copied PDFs | `.idxr-drive-pdfs.db`",
		"| Google client secret and refresh token | the operating system keyring",
		"`IDXR_GOOGLE_CLIENT_ID` | `--google-client-id` | `google.client_id`",
		"`IDXR_GOOGLE_ACCOUNT` | `--google-account` | `google.account`",
		"`idxr google setup` and `idxr google sync` connect to Google only",
	} {
		if !strings.Contains(string(readme), want) {
			t.Errorf("the README lacks %q", want)
		}
	}
	for _, old := range []string{"The one place it writes inside a workspace", "is the one place idxr\nwrites inside", "is the one command that writes inside",
		"three places idxr writes", "The three places it writes", "Slides, PDFs, or Word files",
		"One command is the exception to both rules"} {
		if strings.Contains(string(readme), old) {
			t.Errorf("the README still says %q", old)
		}
	}
	// The help of the program and of web say the same.
	if strings.Contains(webHelp, "the one place") || !strings.Contains(webHelp, "one of the four places") {
		t.Error("idxr web --help still names one place")
	}

	// The commands of the section run as written, and the file the program
	// writes has the form the section shows.
	d, srv := newGoogleDesk(t)
	d.configure(nil)
	srv.Folders["p"] = gdocstest.Folder{Name: "Plans", Parents: []string{"root-id"}}
	srv.Folders["y"] = gdocstest.Folder{Name: "2026", Parents: []string{"p"}}
	plan := gdoc("1AbCdEfGhIjKlMnOpQrStUvWxYz", "Quarterly Plan", "The text of the document, as Drive exports it.\n")
	plan.Parents = []string{"y"}
	srv.Put(plan)
	defer func() {
		files := d.googleFiles()
		if len(files) != 1 {
			t.Fatalf("files %v", files)
		}
		data, _ := os.ReadFile(filepath.Join(d.googleFolder(), files[0]))
		if !strings.Contains(section, "```markdown\n"+string(data)+"```") || !strings.HasPrefix(files[0], "quarterly-plan-") {
			t.Errorf("the section does not show the file the program writes:\n%s", data)
		}
	}()
	for _, command := range []string{"./idxr google setup", "./idxr google sync", "./idxr google sync --dry-run", "./idxr google status", "./idxr index"} {
		if !strings.Contains(section, command) && command != "./idxr google sync --dry-run" {
			t.Errorf("the section does not show %s", command)
		}
		args := strings.Fields(strings.TrimPrefix(command, "./idxr "))
		r := d.runWith(invocation{typed: gdocstest.ClientID + "\n"}, args...)
		wantStatus(t, r, exitOK)
	}
	if !strings.Contains(section, "idxr google sync --dry-run") {
		t.Error("the section does not show the dry run")
	}
}

// The built binary knows the command: its help, its refusals before a
// setup, and the usage text of idxr itself.
func TestHeadlessGoogle(t *testing.T) {
	m := newMachine(t, fixtureNotes(t), nil)
	r := m.run("", "google", "--help")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stderr, "idxr google setup") || r.stdout != "" {
		t.Fatalf("%s", r.stderr)
	}
	for _, args := range [][]string{{"google", "sync"}, {"google", "status"}, {"google", "sync", "--dry-run"}} {
		r := m.run("", args...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "Run idxr google setup in a terminal first") {
			t.Fatalf("%q: %s", args, r.stderr)
		}
	}
	r = m.run("", "google", "status", "--json")
	wantStatus(t, r, exitFailure)
	googleDoc(t, r.stdout, googleStatusKeys)
	// Standard input is not a terminal here.
	r = m.run(gdocstest.ClientID+"\n", "google", "setup")
	wantStatus(t, r, exitUsage)
	if !strings.Contains(r.stderr, "The consent needs a terminal") {
		t.Fatalf("%s", r.stderr)
	}
	r = m.run("", "google", "sync", "--folder", m.notes)
	wantStatus(t, r, exitUsage)
	if exists(filepath.Join(m.notes, "Google Docs")) {
		t.Fatal("a refused run made the folder")
	}
	// The usage text of idxr names the command and the four places.
	r = m.run("", "--help")
	for _, want := range []string{"idxr google setup|sync|status", "./google", "the four places idxr writes inside a folder it indexes", "idxr\ngoogle --help"} {
		if !strings.Contains(r.stdout+r.stderr, want) {
			t.Errorf("idxr --help lacks %q", want)
		}
	}
}

// laterInput is a terminal whose second part is typed only after gate
// closes.
type laterInput struct {
	first, rest io.Reader
	gate        <-chan struct{}
}

func (l *laterInput) Read(p []byte) (int, error) {
	if n, err := l.first.Read(p); n > 0 || err != io.EOF {
		return n, err
	}
	<-l.gate
	return l.rest.Read(p)
}

// Before anything is stored, setup names the account that consented and
// asks. Only a yes stores the grant.
func TestGoogleSetupAsksBeforeItStoresTheGrant(t *testing.T) {
	for answer, stored := range map[string]bool{"y\n": true, "YES\n": true, "n\n": false, "\n": false, "": false, "maybe\n": false} {
		d, srv := newGoogleDesk(t)
		d.googleConfirm = nil // the question is asked in the terminal
		d.configure(nil)
		saved, _ := os.ReadFile(d.cfgPath)
		// The answer is typed once the account is known, as a person does.
		gate := make(chan struct{})
		var once sync.Once
		srv.Before = func(w http.ResponseWriter, r *http.Request) bool {
			if strings.HasSuffix(r.URL.Path, "/about") {
				once.Do(func() { close(gate) })
			}
			return false
		}
		in := &laterInput{first: strings.NewReader(gdocstest.ClientID + "\n"), rest: strings.NewReader(answer), gate: gate}
		r := d.runWith(invocation{terminal: in}, "google", "setup")
		noSecret(t, r)
		if !strings.Contains(r.stderr, "The consent was given by person@gmail.com. Store the grant for this account? [y/N]: ") {
			t.Fatalf("%q: no question: %s", answer, r.stderr)
		}
		if stored {
			wantStatus(t, r, exitOK)
			if len(d.vaultValues()) != 2 {
				t.Fatalf("%q: keyring %v", answer, d.vaultValues())
			}
			continue
		}
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "was not confirmed. Nothing was stored.") || r.stdout != "" || len(d.vaultValues()) != 0 {
			t.Fatalf("%q: %s %v", answer, r.stderr, d.vaultValues())
		}
		if now, _ := os.ReadFile(d.cfgPath); string(now) != string(saved) {
			t.Fatalf("%q: the configuration changed", answer)
		}
	}
}

// The state and the grant belong to one account: a workspace synced for one
// account is not emptied by a sync for another.
func TestGoogleRefusesAnotherAccount(t *testing.T) {
	d, srv := newGoogleDesk(t)
	d.grant(nil)
	srv.Put(gdoc("a", "Alpha", "one"))
	wantStatus(t, d.run("google", "sync"), exitOK)
	files := d.googleFiles()

	// The grant in the keyring turns out to be another account's.
	srv.Email = "other@gmail.com"
	srv.Remove("a")
	r := d.run("google", "sync")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "The stored grant is for other@gmail.com, and the configured account is person@gmail.com. Nothing was changed. Run idxr google setup") {
		t.Fatalf("%s", r.stderr)
	}
	// A setup for the other account, then a sync of the same workspace.
	wantStatus(t, d.setup(), exitOK)
	for _, args := range [][]string{{"google", "sync"}, {"google", "sync", "--dry-run"}} {
		r = d.run(args...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "The documents in this folder were copied from person@gmail.com, and the configured account is other@gmail.com") ||
			!strings.Contains(r.stderr, "nothing was changed") {
			t.Fatalf("%q: %s", args, r.stderr)
		}
	}
	if !reflect.DeepEqual(d.googleFiles(), files) {
		t.Fatalf("files %v", d.googleFiles())
	}
}
