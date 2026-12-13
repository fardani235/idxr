package gdocs_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"idxr/internal/gdocs"
	"idxr/internal/gdocs/gdocstest"
)

func consentOpts(srv *gdocstest.Server) gdocs.ConsentOptions {
	return gdocs.ConsentOptions{
		ClientID: gdocstest.ClientID, ClientSecret: gdocstest.ClientSecret, Version: "test",
		Endpoints: srv.Endpoints(), Open: srv.Browser(), Timeout: 5 * time.Second,
	}
}

// --- 2.1 the consent ---

func TestConsent(t *testing.T) {
	srv := gdocstest.New(t)
	shownURL, wasOpened := "", false
	o := consentOpts(srv)
	o.Show = func(u string, opened bool) { shownURL, wasOpened = u, opened }
	got, err := gdocs.RunConsent(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if got.Account != "person@gmail.com" || got.RefreshToken != gdocstest.RefreshToken {
		t.Fatalf("%+v", got)
	}
	q := srv.AuthQuery()
	for key, want := range map[string]string{
		"scope": "https://www.googleapis.com/auth/drive.readonly", "access_type": "offline", "prompt": "consent",
		"response_type": "code", "client_id": gdocstest.ClientID, "code_challenge_method": "S256",
	} {
		if q.Get(key) != want {
			t.Errorf("%s = %q, want %q", key, q.Get(key), want)
		}
	}
	// 32 random bytes each, base64url.
	if len(q.Get("state")) != 43 || len(q.Get("code_challenge")) != 43 {
		t.Errorf("state %q, challenge %q", q.Get("state"), q.Get("code_challenge"))
	}
	redirect, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || redirect.Scheme != "http" || redirect.Hostname() != "127.0.0.1" || redirect.Path != "/callback" || redirect.Port() == "" {
		t.Errorf("redirect_uri %q", q.Get("redirect_uri"))
	}
	// The URL that was shown is the one that was opened, and it holds no
	// secret.
	if !wasOpened || !strings.HasPrefix(shownURL, srv.URL+"/auth?") || strings.Contains(shownURL, gdocstest.ClientSecret) {
		t.Errorf("shown %q, opened %v", shownURL, wasOpened)
	}
	// The exchange carried the verifier of the challenge (the fake checks
	// it), and the secret went in the body of a POST.
	var exchange *gdocstest.Request
	for _, r := range srv.Requests() {
		if r.Path == "/token" {
			r := r
			exchange = &r
		}
		if strings.Contains(r.Query.Encode(), gdocstest.ClientSecret) {
			t.Errorf("the secret is in the URL of %s", r.Path)
		}
	}
	if exchange == nil || exchange.Method != "POST" || len(exchange.Form.Get("code_verifier")) != 43 ||
		exchange.Form.Get("client_secret") != gdocstest.ClientSecret || exchange.Form.Get("grant_type") != "authorization_code" {
		t.Fatalf("the exchange: %+v", exchange)
	}
	if srv.Count("/about") != 1 {
		t.Error("the account was not asked for")
	}

	// A second consent asks again, with a new state and a new challenge.
	if _, err := gdocs.RunConsent(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	q2 := srv.AuthQuery()
	if q2.Get("prompt") != "consent" || q2.Get("state") == q.Get("state") || q2.Get("code_challenge") == q.Get("code_challenge") {
		t.Errorf("the second consent reused the first: %v", q2)
	}
}

func TestConsentWhenNoBrowserOpens(t *testing.T) {
	srv := gdocstest.New(t)
	o := consentOpts(srv)
	for _, open := range []func(string) error{nil, func(string) error { return errors.New("xdg-open: not found") }} {
		o.Open = open
		called := 0
		o.Show = func(u string, opened bool) {
			called++
			if opened {
				t.Error("Show says a browser was opened")
			}
			// The person opens the printed address themselves; the listener
			// is still there.
			srv.Browser()(u)
		}
		got, err := gdocs.RunConsent(context.Background(), o)
		if err != nil || got.Account == "" || called != 1 {
			t.Fatalf("%v %+v, shown %d times", err, got, called)
		}
	}
}

func TestConsentFromABrowserOnAnotherMachine(t *testing.T) {
	srv := gdocstest.New(t)
	o := consentOpts(srv)
	o.Open = nil
	pasted := make(chan string, 4)
	o.Pasted = pasted
	o.Show = func(u string, _ bool) {
		// The other machine's browser consents and is sent to 127.0.0.1,
		// which there is another machine: the redirect never arrives. The
		// person copies the address the browser ended on.
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := client.Get(u)
		if err != nil {
			t.Error(err)
			return
		}
		resp.Body.Close()
		pasted <- "something else entirely\n"
		pasted <- "http://127.0.0.1:1/callback?state=forged&code=stolen\n"
		pasted <- "  " + resp.Header.Get("Location") + "\n"
	}
	got, err := gdocs.RunConsent(context.Background(), o)
	if err != nil || got.RefreshToken != gdocstest.RefreshToken {
		t.Fatalf("%v %+v", err, got)
	}
}

func TestConsentRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		arm  func(srv *gdocstest.Server)
		want func(err error) bool
		// exchanged says whether the code may have reached the token
		// endpoint.
		exchanged bool
	}{
		{"the person refuses", func(s *gdocstest.Server) { s.Deny = true },
			func(err error) bool { return errors.Is(err, gdocs.ErrConsentRefused) }, false},
		{"a mismatched state", func(s *gdocstest.Server) { s.WrongState = true },
			func(err error) bool { return err != nil && strings.Contains(err.Error(), "no consent arrived") }, false},
		{"a refusal with a mismatched state is not believed", func(s *gdocstest.Server) { s.WrongState, s.Deny = true, true },
			func(err error) bool { return err != nil && !errors.Is(err, gdocs.ErrConsentRefused) }, false},
		{"no account email", func(s *gdocstest.Server) { s.Email = "" },
			func(err error) bool { return errors.Is(err, gdocs.ErrNoEmail) }, true},
		{"no refresh token", func(s *gdocstest.Server) { s.NoRefreshToken = true },
			func(err error) bool { return err != nil && strings.Contains(err.Error(), "no refresh token") }, true},
		{"the Drive permission was left off", func(s *gdocstest.Server) { s.Scope = "openid email" },
			func(err error) bool {
				return err != nil && strings.Contains(err.Error(), "did not include reading Drive")
			}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := gdocstest.New(t)
			tc.arm(srv)
			o := consentOpts(srv)
			o.Timeout = 400 * time.Millisecond
			got, err := gdocs.RunConsent(context.Background(), o)
			if !tc.want(err) {
				t.Fatalf("err = %v", err)
			}
			if got != (gdocs.Consent{}) {
				t.Fatalf("a failed consent returned %+v", got)
			}
			if n := srv.Count("/token"); (n > 0) != tc.exchanged {
				t.Fatalf("%d token requests", n)
			}
		})
	}
}

func TestTheRedirectIsChecked(t *testing.T) {
	srv := gdocstest.New(t)
	o := consentOpts(srv)
	o.Open = nil
	o.Timeout = 5 * time.Second
	statuses := map[string]int{}
	o.Show = func(u string, _ bool) {
		parsed, _ := url.Parse(u)
		q := parsed.Query()
		base := q.Get("redirect_uri")
		state := q.Get("state")
		get := func(name, target string, method string) {
			req, _ := http.NewRequest(method, target, nil)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			statuses[name] = resp.StatusCode
			if strings.Contains(string(body), "stolen") || strings.Contains(string(body), state) || strings.Contains(string(body), "<") {
				t.Errorf("%s: the page reflects its input: %q", name, body)
			}
			if resp.Header.Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain") {
				t.Errorf("%s: headers %v", name, resp.Header)
			}
		}
		// Forgeries first: none of them ends the wait or is exchanged.
		get("no state", base+"?code=stolen", "GET")
		get("wrong state", base+"?state=guess&code=stolen", "GET")
		get("two states", base+"?state="+state+"&state=guess&code=stolen", "GET")
		get("wrong path", strings.TrimSuffix(base, "/callback")+"/other?state="+state+"&code=stolen", "GET")
		get("post", base+"?state="+state+"&code=stolen", "POST")
		if n := srv.Count("/token"); n != 0 {
			t.Errorf("a forged redirect was exchanged (%d)", n)
		}
		// Then the real one.
		srv.Browser()(u)
	}
	got, err := gdocs.RunConsent(context.Background(), o)
	if err != nil || got.Account == "" {
		t.Fatalf("%v %+v", err, got)
	}
	want := map[string]int{"no state": 400, "wrong state": 400, "two states": 400, "wrong path": 404, "post": 404}
	if !reflect.DeepEqual(statuses, want) {
		t.Fatalf("statuses %v, want %v", statuses, want)
	}
}

// Requests that do not match cannot cancel a setup: after any number of
// them, and of lines that are not the redirect, the real one still ends it.
func TestAFloodOfForgedRedirectsDoesNotEndTheConsent(t *testing.T) {
	srv := gdocstest.New(t)
	o := consentOpts(srv)
	o.Open = nil
	o.Timeout = 30 * time.Second
	pasted := make(chan string)
	o.Pasted = pasted
	o.Show = func(u string, _ bool) {
		parsed, _ := url.Parse(u)
		base := parsed.Query().Get("redirect_uri")
		go func() {
			for i := 0; i < 200; i++ {
				if resp, err := http.Get(fmt.Sprintf("%s?state=guess%d&code=x&error=access_denied", base, i)); err == nil {
					resp.Body.Close()
				}
				if i%10 == 0 {
					pasted <- "junk line\n"
				}
			}
			srv.Browser()(u)
		}()
	}
	got, err := gdocs.RunConsent(context.Background(), o)
	if err != nil || got.Account == "" {
		t.Fatalf("%v %+v", err, got)
	}
	if n := srv.Count("/token"); n != 1 {
		t.Fatalf("%d codes were exchanged", n)
	}
}

func TestConsentInterrupted(t *testing.T) {
	srv := gdocstest.New(t)
	o := consentOpts(srv)
	o.Open = nil
	ctx, cancel := context.WithCancel(context.Background())
	o.Show = func(string, bool) { cancel() }
	if _, err := gdocs.RunConsent(ctx, o); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

// --- 1.2 a token-endpoint failure names no secret ---

func TestATokenEndpointFailureNamesNoSecret(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		grant  bool
	}{
		{"a refused client", 401, `{"error":"invalid_client","error_description":"bad secret %s"}`, true},
		{"a refused code", 400, `{"error":"invalid_grant","error_description":"bad code for %s"}`, true},
		{"a server error", 500, `{"error":"server_error","error_description":"cannot check %s"}`, false},
		{"an answer that is not JSON", 502, `<html>upstream said %s</html>`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := gdocstest.New(t)
			srv.Before = func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path == "/token" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					fmt.Fprintf(w, tc.body, r.PostForm.Get("client_secret"))
					return true
				}
				return false
			}
			got, err := gdocs.RunConsent(context.Background(), consentOpts(srv))
			if err == nil || got != (gdocs.Consent{}) {
				t.Fatalf("%v %+v", err, got)
			}
			var grant *gdocs.GrantError
			if errors.As(err, &grant) != tc.grant {
				t.Fatalf("err = %#v", err)
			}
			if strings.Contains(err.Error(), gdocstest.ClientSecret) || strings.Contains(err.Error(), "GOCSPX") {
				t.Fatalf("the message holds the secret: %v", err)
			}
		})
	}
}

func TestOpenerCommand(t *testing.T) {
	const target = "https://accounts.google.com/o/oauth2/v2/auth?x=1&y=2"
	for goos, want := range map[string][]string{
		"linux":   {"xdg-open", target},
		"freebsd": {"xdg-open", target},
		"darwin":  {"open", target},
		"windows": {"rundll32", "url.dll,FileProtocolHandler", target},
	} {
		name, args := gdocs.OpenerCommand(goos, target)
		if got := append([]string{name}, args...); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, want %v", goos, got, want)
		}
	}
	if name, _ := gdocs.OpenerCommand("plan9", target); name != "" {
		t.Errorf("plan9 opens with %q", name)
	}
	if err := gdocs.OpenBrowser("plan9", target); err == nil {
		t.Error("a system without an opener opened a browser")
	}
}

func TestEndpointsMustBeHTTPS(t *testing.T) {
	for _, bad := range []gdocs.Endpoints{
		{TokenURL: "http://oauth2.googleapis.com/token"}, {DriveURL: "http://www.googleapis.com/drive/v3"},
		{AuthURL: "ftp://accounts.google.com/"}, {DriveURL: "https://user:pass@example.com/"}, {TokenURL: "not a url"},
	} {
		_, err := gdocs.RunConsent(context.Background(), gdocs.ConsentOptions{ClientID: gdocstest.ClientID, ClientSecret: "s", Endpoints: bad})
		if err == nil || !strings.Contains(err.Error(), "endpoint") {
			t.Errorf("%+v: err = %v", bad, err)
		}
		o := gdocs.Options{Root: t.TempDir(), ClientID: gdocstest.ClientID, Account: "a@gmail.com",
			Grant: gdocs.Grant{ClientSecret: "s", RefreshToken: "r"}, Endpoints: bad}
		if _, err := gdocs.Sync(context.Background(), o); err == nil || !strings.Contains(err.Error(), "endpoint") {
			t.Errorf("%+v: sync err = %v", bad, err)
		}
	}
}
