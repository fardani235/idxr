package gdocs

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

// callbackPath is the path of the loopback redirect.
const callbackPath = "/callback"

// oauthConfig is the person's OAuth client as the oauth2 package takes it.
// The secret is sent in the request body, never in a URL or a header that a
// proxy would log.
func oauthConfig(clientID, clientSecret string, ep Endpoints, redirect string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Endpoint:     oauth2.Endpoint{AuthURL: ep.AuthURL, TokenURL: ep.TokenURL, AuthStyle: oauth2.AuthStyleInParams},
		RedirectURL:  redirect,
		Scopes:       []string{Scope},
	}
}

// tokenFailure turns an error of the token endpoint into one whose text
// holds no secret: the error code and description Google gave, cleaned and
// scrubbed, and never the body of the answer. A grant or a client Google
// refuses is a *GrantError.
func tokenFailure(err error, scrub func(string) string) error {
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		code := oneLine(scrub(re.ErrorCode), 60)
		switch re.ErrorCode {
		case "invalid_grant", "invalid_client", "unauthorized_client", "deleted_client", "access_denied":
			return &GrantError{Reason: code}
		}
		status := 0
		if re.Response != nil {
			status = re.Response.StatusCode
		}
		text := fmt.Sprintf("the token endpoint answered %d", status)
		if code != "" {
			text += " (" + code + ")"
		}
		if d := oneLine(scrub(re.ErrorDescription), 200); d != "" {
			text += ": " + d
		}
		return errors.New(text)
	}
	return errors.New("the token endpoint could not be used: " + oneLine(scrub(err.Error()), maxErrorRunes))
}

// tokens hands out access tokens for a stored grant, getting a new one when
// the last has expired or was refused.
type tokens struct {
	conf   *oauth2.Config
	client *http.Client
	save   func(string) error

	mu      sync.Mutex
	refresh string
	current *oauth2.Token
}

func newTokens(opts Options, ep Endpoints, client *http.Client) *tokens {
	return &tokens{
		conf:    oauthConfig(opts.ClientID, opts.Grant.ClientSecret, ep, ""),
		client:  client,
		save:    opts.SaveRefreshToken,
		refresh: opts.Grant.RefreshToken,
	}
}

// scrub removes the client secret, the refresh token, and the access token
// from a text.
func (t *tokens) scrub(text string) string {
	access := ""
	if t.current != nil {
		access = t.current.AccessToken
	}
	return redact(text, t.conf.ClientSecret, t.refresh, access)
}

// token returns an access token. With force, or when there is none that is
// still good, the refresh token is exchanged for a new one.
func (t *tokens) token(ctx context.Context, force bool) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !force && t.current != nil && t.current.Valid() {
		return t.current.AccessToken, nil
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, t.client)
	tok, err := t.conf.TokenSource(ctx, &oauth2.Token{RefreshToken: t.refresh}).Token()
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return "", cerr
		}
		return "", tokenFailure(err, t.scrub)
	}
	if tok.AccessToken == "" {
		return "", errors.New("the token endpoint returned no access token")
	}
	if tok.RefreshToken != "" && tok.RefreshToken != t.refresh {
		// Google replaced the refresh token. The old one may stop working,
		// so the new one is kept for the next run, and the access token is
		// not used until it is: a later call tries the save again.
		if t.save != nil {
			if err := t.save(tok.RefreshToken); err != nil {
				return "", errors.New("Google issued a new refresh token and it could not be stored in the keyring: " +
					oneLine(redact(err.Error(), t.conf.ClientSecret, t.refresh, tok.RefreshToken, tok.AccessToken), maxErrorRunes))
			}
		}
		t.refresh = tok.RefreshToken
	}
	t.current = tok
	return tok.AccessToken, nil
}

// OpenerCommand is the command that opens a URL in the person's browser on
// the operating system goos, or "" where there is none to try.
func OpenerCommand(goos, target string) (name string, args []string) {
	switch goos {
	case "linux", "freebsd", "netbsd", "openbsd", "dragonfly":
		return "xdg-open", []string{target}
	case "darwin":
		return "open", []string{target}
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", target}
	}
	return "", nil
}

// OpenBrowser starts the opener of goos with target. The URL is one
// argument and no shell is involved. The opener is not waited for.
func OpenBrowser(goos, target string) error {
	name, args := OpenerCommand(goos, target)
	if name == "" {
		return errors.New("there is no command to open a browser with on this system")
	}
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// ConsentOptions are what the consent flow needs.
type ConsentOptions struct {
	ClientID     string
	ClientSecret string
	// Version names this build in the user agent.
	Version string
	// Open opens the authorization URL in a browser; nil opens nothing.
	Open func(target string) error
	// Show is called with the authorization URL, and whether a browser was
	// opened with it. The URL is always shown: a terminal whose browser is
	// on another machine has no other way to it.
	Show func(authURL string, opened bool)
	// Pasted, when set, carries lines typed in the terminal. A line that is
	// the address the browser was sent back to is taken as the redirect,
	// which is how the consent ends when the browser is on another machine
	// and cannot reach this one.
	Pasted <-chan string

	// Endpoints replace Google's addresses; a test sets them.
	Endpoints Endpoints
	// Transport replaces the default transport.
	Transport http.RoundTripper
	// Timeout replaces ConsentTimeout.
	Timeout time.Duration
}

// Consent is what a completed consent gives.
type Consent struct {
	// Account is the email address of the account that consented.
	Account string
	// RefreshToken is the grant to store.
	RefreshToken string
}

// redirect is one answer to the consent: a code, or the error Google sent
// in its place.
type redirect struct {
	code string
	err  error
}

// readRedirect checks the query of a redirect. ok is false for one that
// does not carry this flow's state; such a request is not an answer, and
// neither its code nor its error is used.
func readRedirect(q url.Values, state string) (r redirect, ok bool) {
	got := q.Get("state")
	if len(q["state"]) != 1 || subtle.ConstantTimeCompare([]byte(got), []byte(state)) != 1 {
		return r, false
	}
	if e := q.Get("error"); e != "" {
		if e == "access_denied" {
			return redirect{err: ErrConsentRefused}, true
		}
		return redirect{err: fmt.Errorf("Google answered the consent with %q", oneLine(e, 60))}, true
	}
	code := q.Get("code")
	if code == "" || len(code) > 4096 {
		return redirect{err: errors.New("the redirect carried no authorization code")}, true
	}
	return redirect{code: code}, true
}

// RunConsent runs the OAuth consent for the drive.readonly scope: it
// listens on 127.0.0.1, sends the person to Google with an anti-forgery
// state and a PKCE challenge, asks for consent every time so a refresh
// token is issued, checks the state of the redirect, exchanges the code,
// and reads the account. It stores nothing; the caller does, and only when
// the error is nil.
func RunConsent(ctx context.Context, opts ConsentOptions) (Consent, error) {
	var out Consent
	ep, err := opts.Endpoints.resolve()
	if err != nil {
		return out, err
	}
	scrub := func(s string) string { return redact(s, opts.ClientSecret) }
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return out, fmt.Errorf("listen on 127.0.0.1 for the redirect: %w", err)
	}
	defer listener.Close()
	host := listener.Addr().String()
	conf := oauthConfig(opts.ClientID, opts.ClientSecret, ep, "http://"+host+callbackPath)

	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return out, err
	}
	state := base64.RawURLEncoding.EncodeToString(raw[:])
	verifier := oauth2.GenerateVerifier()
	authURL := conf.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.ApprovalForce, oauth2.S256ChallengeOption(verifier))

	// The first redirect that carries the state ends the wait. Any other
	// request is refused and changes nothing: it neither answers the
	// consent nor ends it, so another process or a web page cannot cancel a
	// setup. The wait is bounded by the timeout alone.
	answers := make(chan redirect, 1)
	var mu sync.Mutex
	answered := false
	give := func(r redirect) {
		mu.Lock()
		defer mu.Unlock()
		if !answered {
			answered = true
			answers <- r
		}
	}
	refuse := func() {}
	server := &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		MaxHeaderBytes:    64 << 10,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			if r.Method != http.MethodGet || r.URL.Path != callbackPath || r.Host != host {
				refuse()
				http.Error(w, "This is not the redirect idxr is waiting for.", http.StatusNotFound)
				return
			}
			got, ok := readRedirect(r.URL.Query(), state)
			if !ok {
				refuse()
				http.Error(w, "This redirect does not match the consent idxr started, and was refused.", http.StatusBadRequest)
				return
			}
			give(got)
			if got.err != nil {
				fmt.Fprintln(w, "idxr did not get a consent. You can close this tab and look at the terminal.")
				return
			}
			fmt.Fprintln(w, "idxr has the consent. You can close this tab and go back to the terminal.")
		}),
	}
	go server.Serve(listener)
	defer server.Close()

	opened := false
	if opts.Open != nil {
		opened = opts.Open(authURL) == nil
	}
	if opts.Show != nil {
		opts.Show(authURL, opened)
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = ConsentTimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	pasted := opts.Pasted
	var answer redirect
wait:
	for {
		select {
		case answer = <-answers:
			break wait
		case line, open := <-pasted:
			if !open {
				pasted = nil
				continue
			}
			// The address the browser was sent to, copied from its address
			// bar. It is held to the same checks as a request.
			u, err := url.Parse(strings.TrimSpace(line))
			if err != nil || u.Scheme != "http" || u.Host != host || u.Path != callbackPath {
				refuse()
				continue
			}
			if got, ok := readRedirect(u.Query(), state); ok {
				give(got)
			} else {
				refuse()
			}
		case <-ctx.Done():
			return out, ctx.Err()
		case <-timer.C:
			return out, fmt.Errorf("no consent arrived within %s", timeout)
		}
	}
	if answer.err != nil {
		return out, answer.err
	}

	client := newClient(opts.Transport)
	tok, err := conf.Exchange(context.WithValue(ctx, oauth2.HTTPClient, client), answer.code, oauth2.VerifierOption(verifier))
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return out, cerr
		}
		return out, tokenFailure(err, scrub)
	}
	scrub = func(s string) string { return redact(s, opts.ClientSecret, tok.RefreshToken, tok.AccessToken) }
	if tok.AccessToken == "" {
		return out, errors.New("the token endpoint returned no access token")
	}
	if tok.RefreshToken == "" {
		return out, errors.New("Google returned no refresh token, so the grant cannot be kept")
	}
	if granted, ok := tok.Extra("scope").(string); ok && granted != "" && !strings.Contains(" "+granted+" ", " "+Scope+" ") {
		return out, errors.New("the consent did not include reading Drive, which the copy needs; run the setup again and leave that permission on")
	}
	d := newDrive(ep.DriveURL, client, opts.Version, nil,
		func(context.Context, bool) (string, error) { return tok.AccessToken, nil }, scrub)
	account, err := d.about(ctx)
	if err != nil {
		var g *GrantError
		if errors.As(err, &g) {
			return out, errors.New("Drive refused the token the consent gave")
		}
		return out, err
	}
	if account == "" {
		return out, ErrNoEmail
	}
	return Consent{Account: account, RefreshToken: tok.RefreshToken}, nil
}
