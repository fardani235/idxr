// Package gdocs keeps local Markdown copies of the Google Docs a person owns
// in a managed folder inside a workspace, so idxr indexes and cites them
// like any note.
//
// A person gives the OAuth client of their own Google Cloud project and
// consents once; the refresh token and the client secret are kept in the
// operating system keyring. A sync lists the owned, non-trashed Google Docs
// through the Drive API, exports each as Markdown, and writes one file per
// document under <workspace>/Google Docs, recording what it wrote in a
// hidden state database there.
//
// Everything Drive returns is untrusted, and so is the state database, which
// sits in a folder anything can write. A request goes only to the Drive
// endpoint, follows no redirect, and stops at size and time limits. A title
// and a folder path are cleaned to one line and escaped before they are
// written, names that reach the file system are built from a safe character
// set, and every file operation is confined to the Google Docs folder. A
// file the state does not record is never overwritten or removed, and
// neither the client secret nor a token is ever part of a message.
package gdocs

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Folder is the name of the managed folder inside a workspace.
const Folder = "Google Docs"

// The hidden files the source keeps in the Google Docs folder. The indexer
// skips hidden entries, so it never reads them.
const (
	StateFile     = ".idxr-google.db"
	damagedPrefix = ".idxr-google.db.damaged-"
	lockName      = ".idxr-google.lock"
	tempPrefix    = ".tmp-"
)

// Scope is the one OAuth scope the source asks for. It can read all of
// Drive; the source only lists owned Google Docs, exports them, and reads
// the names of their folders.
const Scope = "https://www.googleapis.com/auth/drive.readonly"

// docMime is the MIME type of a Google Doc, and exportMime the form it is
// exported in.
const (
	docMime    = "application/vnd.google-apps.document"
	exportMime = "text/markdown"
)

// Limits on what Drive, or an edited state, can make a run do or hold.
const (
	// MaxExportBytes is Drive's ceiling for one exported document. A larger
	// answer is refused here as well.
	MaxExportBytes = 10 << 20
	// MaxDocuments is the most documents one account's listing may hold.
	MaxDocuments = 100_000
	// MaxTitleRunes is the longest title or folder name that is written.
	MaxTitleRunes = 200
	// MaxSlugBytes is the longest slug in a file name.
	MaxSlugBytes = 60
	// MaxPathRunes is the longest Drive folder path that is written.
	MaxPathRunes = 1000
	// MaxDepth is the most ancestors of a document that are walked.
	MaxDepth = 100
	// RequestTimeout bounds one request, from the connection to the last
	// byte.
	RequestTimeout = 2 * time.Minute
	// MaxAttempts is the most times one request is sent when Drive answers
	// with a rate limit or a server error.
	MaxAttempts = 5
	// MaxBackoff is the longest wait between two attempts, and the longest
	// Retry-After that is obeyed.
	MaxBackoff = 60 * time.Second
	// ConsentTimeout is how long setup waits for the consent.
	ConsentTimeout = 15 * time.Minute

	// pageSize is the number of documents asked for in one listing page,
	// and maxPages the most pages one listing reads.
	pageSize = 1000
	maxPages = MaxDocuments/pageSize + 100
	// maxListBytes is the most of one listing page that is read, and
	// maxMetaBytes the most of any other JSON answer.
	maxListBytes = 32 << 20
	maxMetaBytes = 256 << 10
	// maxHeaderBytes is the most response header bytes that are read.
	maxHeaderBytes = 256 << 10
	// maxLinkBytes is the longest Drive link that is written.
	maxLinkBytes = 2048
	// maxFolderEntries is the most entries of the folder a run looks at.
	maxFolderEntries = 200_000
	// maxErrorRunes is the longest error text that is recorded.
	maxErrorRunes = 300
)

// ErrBusy says another google command is writing the folder.
var ErrBusy = errors.New("another google command is writing this folder")

// errNoState says the folder holds no state yet.
var errNoState = errors.New("no document has been synced into this folder")

// ErrInterrupted says the last sync was killed before it finished, so the
// state holds a journal that has to be rolled back before it can be read.
// The next sync repairs it in place.
var ErrInterrupted = errors.New("the last google sync was interrupted")

// ErrNoGrant says the keyring does not hold the client secret and the
// refresh token of the account: setup has not been run here.
var ErrNoGrant = errors.New("the keyring holds no Google grant for this account")

// ErrConsentRefused says the person refused the consent.
var ErrConsentRefused = errors.New("the consent was refused")

// ErrNoEmail says Google named no email address for the account.
var ErrNoEmail = errors.New("Google returned no email address for the account")

// NewerStateError refuses a state database written by a newer build.
type NewerStateError struct {
	Path  string
	Found int
	// Supported is the newest version this build reads, and Label names
	// the state; zero values are those of the Google Docs state.
	Supported int
	Label     string
}

func (e *NewerStateError) Error() string {
	supported, label := e.Supported, e.Label
	if supported == 0 {
		supported = stateVersion
	}
	if label == "" {
		label = docsState.label
	}
	return fmt.Sprintf("the %s %s has version %d, and this build reads up to version %d; use the newer idxr that wrote it",
		label, e.Path, e.Found, supported)
}

// GrantError says Google refused the stored grant: the refresh token was
// revoked or expired, or the client is not the one it was issued to. Only a
// new setup helps. Its text never holds a secret.
type GrantError struct {
	// Reason is the error code Google gave, cleaned, or "".
	Reason string
}

func (e *GrantError) Error() string {
	if e.Reason == "" {
		return "Google refused the stored grant"
	}
	return "Google refused the stored grant (" + e.Reason + ")"
}

// AccountError says the grant or the state belongs to another Google
// account than the configured one. Nothing is changed.
type AccountError struct {
	// Configured is the account of the configuration, and Found the one
	// the grant or the state is for. InState says Found is the state's.
	Configured, Found string
	InState           bool
	// Folder is the managed folder the state is in: Folder or PDFFolder.
	// Empty is Folder.
	Folder string
}

func (e *AccountError) Error() string {
	if e.InState {
		what := "documents"
		if e.Folder == PDFFolder {
			what = "PDFs"
		}
		return "the " + what + " in this folder were copied from " + e.Found + ", and the configured account is " + e.Configured
	}
	return "the stored grant is for " + e.Found + ", and the configured account is " + e.Configured
}

// FolderError says the Google Docs or the Drive PDFs entry of the
// workspace is not a real folder.
type FolderError struct{ Path string }

func (e *FolderError) Error() string {
	return e.Path + " is not a folder; the google source writes only to a real folder of that name"
}

// Endpoints are the addresses the source talks to. The zero value is
// Google's; a test names a server on this machine.
type Endpoints struct {
	// AuthURL is where the person consents, TokenURL where a code or a
	// refresh token is exchanged, and DriveURL the base of the Drive API.
	AuthURL, TokenURL, DriveURL string
}

// Google's endpoints.
const (
	googleAuthURL  = "https://accounts.google.com/o/oauth2/v2/auth"
	googleTokenURL = "https://oauth2.googleapis.com/token"
	googleDriveURL = "https://www.googleapis.com/drive/v3"
)

// resolve fills the empty addresses with Google's and refuses one that
// would send a token in the clear: every address is https, or http to this
// machine, which only a test uses.
func (e Endpoints) resolve() (Endpoints, error) {
	if e.AuthURL == "" {
		e.AuthURL = googleAuthURL
	}
	if e.TokenURL == "" {
		e.TokenURL = googleTokenURL
	}
	if e.DriveURL == "" {
		e.DriveURL = googleDriveURL
	}
	e.DriveURL = strings.TrimRight(e.DriveURL, "/")
	for _, raw := range []string{e.AuthURL, e.TokenURL, e.DriveURL} {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || u.User != nil {
			return e, fmt.Errorf("the endpoint %q is not a URL", oneLine(raw, 200))
		}
		host := u.Hostname()
		if u.Scheme == "https" || (u.Scheme == "http" && (host == "127.0.0.1" || host == "localhost" || host == "::1")) {
			continue
		}
		return e, fmt.Errorf("the endpoint %q is not https", oneLine(raw, 200))
	}
	return e, nil
}

// SecretStore keeps one secret outside the configuration file. The keyring
// stores of idxr have this form.
type SecretStore interface {
	Get() (string, error)
	Set(value string) error
	Delete() error
}

// Grant is what setup stored: the secret of the person's OAuth client and
// the refresh token of the consent.
type Grant struct {
	ClientSecret string
	RefreshToken string
}

// Options say which folder a command works on and how it reaches Drive.
type Options struct {
	// Root is the resolved folder of the workspace. The documents go to
	// Root/Google Docs.
	Root string
	// Version names this build in the user agent.
	Version string
	// ClientID and Account are the public half of the setup.
	ClientID string
	Account  string
	// Grant is the secret half, read from the keyring.
	Grant Grant
	// SaveRefreshToken, when set, is called when Google issues another
	// refresh token in place of the stored one.
	SaveRefreshToken func(token string) error
	// DryRun lists and reports, and writes nothing at all.
	DryRun bool
	// Progress, when set, is called as documents are exported and PDFs
	// downloaded.
	Progress func(Progress)
	// DownloadTimeout replaces PDFTimeout; a test sets it.
	DownloadTimeout time.Duration

	// Endpoints replace Google's addresses; a test sets them.
	Endpoints Endpoints
	// Transport replaces the default transport.
	Transport http.RoundTripper
	// Wait replaces the pause before a request is sent again; nil sleeps.
	// It returns early with the context's error.
	Wait func(ctx context.Context, d time.Duration) error
	// Now replaces the clock; nil is time.Now.
	Now func() time.Time
}

func (o Options) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// Progress is one step of a sync.
type Progress struct {
	// Done is the number of documents asked for so far, of Total.
	Done, Total int
	// Title is the document being exported, or the PDF being downloaded.
	Title string
	// PDF says the step is a PDF download.
	PDF bool
}

// PDFResult is what a PDF sync did, or with DryRun what it would do.
type PDFResult struct {
	// Listed is the number of owned PDFs Drive listed. Each one is in
	// exactly one of Downloaded, Unchanged, and Failed.
	Listed int
	// Downloaded is the number of PDFs whose bytes were downloaded and
	// written: Added new ones and Updated existing ones.
	Downloaded int
	Added      int
	Updated    int
	// Unchanged is the number of PDFs whose bytes were not downloaded. It
	// counts the Renamed files and the Adopted ones as well.
	Unchanged int
	// Renamed is the number of files given a new name for a new title.
	Renamed int
	// Removed is the number of PDF files removed.
	Removed int
	// Failed is the number of PDFs that could not be copied.
	Failed int
	// Adopted is the number of files taken into a state that did not
	// record them.
	Adopted int
	// PDFs is the number of PDFs in the state after the run.
	PDFs int
	// Incomplete says the listing did not cover everything, so nothing was
	// removed.
	Incomplete bool
	// Rebuilt says the run made a new state.
	Rebuilt bool
	// Problems are one line per PDF or file the run could not handle.
	Problems []string
	// Notes are things the person should know that are not problems.
	Notes []string
}

// Result is what a sync did, or with DryRun what it would do.
type Result struct {
	// Listed is the number of owned Google Docs Drive listed. Each one is
	// in exactly one of Exported, Unchanged, and Failed.
	Listed int
	// Exported is the number of document files written: Added new ones and
	// Updated existing ones.
	Exported int
	Added    int
	Updated  int
	// Unchanged is the number of documents whose file was left as it is.
	Unchanged int
	// Removed is the number of document files removed.
	Removed int
	// Failed is the number of documents that could not be copied.
	Failed int
	// Adopted is the number of files taken into a state that did not
	// record them.
	Adopted int
	// Documents is the number of documents in the state after the run.
	Documents int
	// Incomplete says the listing did not cover everything, so nothing was
	// removed.
	Incomplete bool
	// Rebuilt says the run made a new state.
	Rebuilt bool
	// Problems are one line per document or file the run could not handle.
	Problems []string
	// Notes are things the person should know that are not problems.
	Notes []string
}

// Status is the state of a folder as status shows it.
type Status struct {
	Documents int
	// Failed is the number of documents whose last export failed.
	Failed    int
	LastSync  time.Time
	LastError string
}
