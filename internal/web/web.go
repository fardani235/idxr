// Package web keeps readable local copies of web pages in a managed folder
// inside a workspace, as Markdown files that idxr indexes like any note.
//
// A person adds a URL as a seed. A sync fetches each seed and, one level
// deep, the links in its main text that stay on the same host; it writes one
// Markdown file per page under <workspace>/Web and records what it wrote in a
// hidden state database there.
//
// Everything a site returns is untrusted, and so is the state database,
// which sits in a folder anything can write. A fetch uses http or https,
// connects only to public addresses, follows a bounded number of redirects,
// obeys robots.txt, and stops at size, time, and node limits. Text is cleaned
// of control characters and escaped before it is written, only links to http
// and https are written as links, names that reach the file system are built
// from a safe character set, and every file operation is confined to the Web
// folder. A file the state does not record is never overwritten or removed.
package web

import (
	"errors"
	"fmt"
	"net/http"
	"time"
)

// Folder is the name of the managed folder inside a workspace.
const Folder = "Web"

// The hidden files the source keeps in the Web folder. The indexer skips
// hidden entries, so it never reads them.
const (
	StateFile     = ".idxr-web.db"
	damagedPrefix = ".idxr-web.db.damaged-"
	lockName      = ".idxr-web.lock"
	tempPrefix    = ".tmp-"
)

// Limits on what a site, or an edited state, can make a run do or hold.
const (
	// MaxBodyBytes is the most of a page that is read.
	MaxBodyBytes = 5 << 20
	// MaxNodes is the most nodes a page may parse to.
	MaxNodes = 200_000
	// MaxDepth is the deepest element nesting that is read.
	MaxDepth = 1000
	// MaxRedirects is the most redirects one fetch follows.
	MaxRedirects = 5
	// FetchTimeout bounds one request, from the connection to the last byte.
	FetchTimeout = 30 * time.Second
	// MaxLinksPerSeed is the most links of one seed that are fetched.
	MaxLinksPerSeed = 50
	// MaxPagesPerRun is the most pages one sync fetches.
	MaxPagesPerRun = 200
	// MaxSeeds is the most seeds a state may hold.
	MaxSeeds = 1000
	// MaxURLBytes is the longest URL that is recorded or fetched.
	MaxURLBytes = 2048
	// MaxTitleRunes is the longest title that is written.
	MaxTitleRunes = 200
	// MaxSlugBytes is the longest slug in a file name.
	MaxSlugBytes = 60
	// DefaultDelay is the wait between two requests to one host, and
	// MaxDelay the longest Crawl-delay that is obeyed.
	DefaultDelay = time.Second
	MaxDelay     = 10 * time.Second
	// maxRobotsBytes is the most of a robots.txt that is read, and
	// maxRobotsRules the most rules of one that are kept.
	maxRobotsBytes = 512 << 10
	maxRobotsRules = 5000
	// maxHeaderBytes is the most response header bytes that are read.
	maxHeaderBytes = 256 << 10
	// maxAdoptBytes is the largest page file a lost state adopts.
	maxAdoptBytes = 16 << 20
	// maxFolderEntries is the most entries of the Web folder a run looks at.
	maxFolderEntries = 100_000
	// maxErrorRunes is the longest error text that is recorded.
	maxErrorRunes = 300
)

// ErrBusy says another web command is writing the folder.
var ErrBusy = errors.New("another web command is writing this folder")

// ErrNoState says nothing has been added to the folder yet.
var ErrNoState = errors.New("no web page has been added for this folder")

// ErrInterrupted says the last web run was killed before it finished, so the
// state holds a journal that has to be rolled back before it can be read.
// The next writing command repairs it in place.
var ErrInterrupted = errors.New("the last web run was interrupted")

// ErrListFull says the seed list already holds as many URLs as it keeps.
var ErrListFull = errors.New("the URL list is full")

// NewerStateError refuses a state database written by a newer build.
type NewerStateError struct {
	Path  string
	Found int
}

func (e *NewerStateError) Error() string {
	return fmt.Sprintf("the web state %s has version %d, and this build reads up to version %d; use the newer idxr that wrote it",
		e.Path, e.Found, stateVersion)
}

// URLError says a URL cannot be added or fetched, and why.
type URLError struct {
	Reason string
}

func (e *URLError) Error() string { return e.Reason }

// NotSeedError says a URL to remove is not in the seed list.
type NotSeedError struct{ URL string }

func (e *NotSeedError) Error() string { return "it is not an added URL: " + e.URL }

// Options say which folder a command works on and how it reaches the web.
type Options struct {
	// Root is the resolved folder of the workspace. The pages go to
	// Root/Web.
	Root string
	// Version names this build in the user agent.
	Version string
	// DryRun fetches and reports, and writes nothing at all.
	DryRun bool
	// Progress, when set, is called as pages are fetched.
	Progress func(Progress)

	// Transport replaces the guarded transport. A test sets it to reach a
	// server on this machine, which the guarded one refuses.
	Transport http.RoundTripper
	// Wait replaces the pause between requests; nil sleeps.
	Wait func(d time.Duration)
	// Now replaces the clock; nil is time.Now.
	Now func() time.Time

	// maxNodes, maxBody, and timeout replace the limits in this package's
	// tests; zero is the limit.
	maxNodes int
	maxBody  int64
	timeout  time.Duration
}

func (o Options) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// Progress is one step of a sync.
type Progress struct {
	// Done is the number of pages asked for so far.
	Done int
	// URL is the page being fetched.
	URL string
}

// Result is what a sync did, or with DryRun what it would do.
type Result struct {
	// Fetched is the number of pages a site answered, changed or not.
	Fetched int
	// Unchanged is the number of pages whose text and file were as recorded.
	Unchanged int
	// Written is the number of page files written: Added new ones and
	// Updated existing ones.
	Written int
	Added   int
	Updated int
	// Removed is the number of page files removed.
	Removed int
	// Adopted is the number of page files taken into a state that did not
	// record them.
	Adopted int
	// Considered is the number of pages the run had to look at: every seed
	// and every same-host link. Dropped is how many of them a cap left out.
	Considered int
	Dropped    int
	// Seeds and Pages are the counts in the state after the run.
	Seeds int
	Pages int
	// Nothing says there was nothing to sync: no Web folder, or no seed.
	Nothing bool
	// Rebuilt says the run made a new state, so the seed list is empty.
	Rebuilt bool
	// Problems are one line per page or file the run could not handle.
	Problems []string
	// Notes are things the person should know that are not problems.
	Notes []string
}

// SeedStatus is one seed as status shows it.
type SeedStatus struct {
	URL string
	// Page is the final URL of the seed's page, or "" before its first
	// successful fetch.
	Page string
	// Error is why the last fetch failed, or "".
	Error string
	// Attempted is when it was last fetched; zero means never.
	Attempted time.Time
}

// Status is the state of a folder as status shows it.
type Status struct {
	Seeds     []SeedStatus
	Pages     int
	LastSync  time.Time
	LastError string
}

// Change is the result of an add or a remove.
type Change struct {
	// URL is the URL as it was recorded or looked for.
	URL string
	// Duplicate says the URL was already a seed.
	Duplicate bool
	// Seeds and Pages are the list and the page count after the change.
	Seeds []SeedStatus
	Pages int
	// Problems are things that went wrong beside the change, such as a
	// state that was damaged and replaced. Notes are things to know.
	Problems []string
	Notes    []string
}
