package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// notPublicError says a connection was refused because its address is not a
// public one.
type notPublicError struct{ addr string }

func (e *notPublicError) Error() string {
	return "its address " + e.addr + " is not a public one, and the web source connects only to public addresses"
}

// guardedTransport is the transport of a real run. The address check is made
// where the connection is made, on the address that is connected to, so a
// host name that resolves to this machine or the local network, a redirect
// there, and a DNS answer that changes between a check and the connection
// are all refused. No proxy is used: a proxy would make the connection
// itself, past the check.
func guardedTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: guardDial}
	return &http.Transport{
		Proxy:                  nil,
		DialContext:            dialer.DialContext,
		ForceAttemptHTTP2:      true,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  FetchTimeout,
		MaxResponseHeaderBytes: maxHeaderBytes,
		MaxIdleConns:           4,
		IdleConnTimeout:        30 * time.Second,
	}
}

// guardDial is the dialer's control function: it sees the address a
// connection is about to be opened to, after any name was resolved, and
// refuses one that is not public.
func guardDial(network, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return &notPublicError{addr: oneLine(address, 80)}
	}
	if !publicAddr(ap.Addr()) {
		return &notPublicError{addr: ap.Addr().String()}
	}
	return nil
}

// fetchKind says how a fetch ended.
type fetchKind int

const (
	// fetchFailed is every outcome that keeps what is held: a refusal, a
	// limit, a status that is not a page, a network failure.
	fetchFailed fetchKind = iota
	fetchPage
	fetchNotModified
	fetchGone
)

// fetched is the outcome of one page fetch.
type fetched struct {
	kind fetchKind
	// final is the URL that answered, after redirects. It is set for a
	// page, a 304, and a gone page.
	final *url.URL
	// status is the HTTP status of the last answer, or 0.
	status int
	// reason says why a fetch failed.
	reason string

	body         []byte
	contentType  string
	etag         string
	lastModified string
}

// fetcher makes the requests of one run, one at a time.
type fetcher struct {
	client *http.Client
	agent  string
	// wait replaces the pause between requests; nil waits on a timer.
	wait func(time.Duration)
	// robots holds one answer per scheme and host for the run.
	robots map[string]*robots
	// asked are the hosts a request was already sent to: the next one waits.
	asked map[string]bool
	// timeout bounds one request; a test shortens it.
	timeout time.Duration
	// maxBody is the most bytes of a page that are read.
	maxBody int64
}

func newFetcher(opts Options) *fetcher {
	transport := opts.Transport
	if transport == nil {
		transport = guardedTransport()
	}
	version := oneLine(opts.Version, 40)
	if version == "" {
		version = "dev"
	}
	f := &fetcher{
		client: &http.Client{
			Transport: transport,
			// Every redirect is followed here, so that the scheme, the
			// robots rules, and the wait apply to each target.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		agent:   "idxr/" + version + " (+local archive)",
		wait:    opts.Wait,
		robots:  map[string]*robots{},
		asked:   map[string]bool{},
		timeout: FetchTimeout,
		maxBody: MaxBodyBytes,
	}
	if opts.timeout > 0 {
		f.timeout = opts.timeout
	}
	if opts.maxBody > 0 {
		f.maxBody = opts.maxBody
	}
	return f
}

func (f *fetcher) close() {
	f.client.CloseIdleConnections()
}

func hostKey(u *url.URL) string { return u.Scheme + "://" + u.Host }

// pause waits before a request to a host that was already asked in this run:
// the host's Crawl-delay, or one second.
func (f *fetcher) pause(ctx context.Context, u *url.URL, delay time.Duration) {
	key := hostKey(u)
	if !f.asked[key] {
		f.asked[key] = true
		return
	}
	if delay <= 0 {
		delay = DefaultDelay
	}
	if delay > MaxDelay {
		delay = MaxDelay
	}
	if ctx.Err() != nil {
		return
	}
	if f.wait != nil {
		f.wait(delay)
		return
	}
	// The wait ends at once when the run is interrupted.
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}

// get sends one GET and returns the response with its body open. done
// must be called when the body has been read.
func (f *fetcher) get(ctx context.Context, u *url.URL, header map[string]string) (resp *http.Response, done func(), err error) {
	rctx, cancel := context.WithTimeout(ctx, f.timeout)
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, u.String(), nil)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	req.Header.Set("User-Agent", f.agent)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err = f.client.Do(req)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	body := resp.Body
	return resp, func() { body.Close(); cancel() }, nil
}

// failure is a network error as a short reason, without the URL, which the
// report already names.
func (f *fetcher) failure(err error) string {
	var np *notPublicError
	if errors.As(err, &np) {
		return np.Error()
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return fmt.Sprintf("it took longer than %d seconds", int(f.timeout.Seconds()))
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return "the request failed: " + oneLine(err.Error(), 200)
}

func isRedirect(status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	}
	return false
}

// next is the target of a redirect, checked as every URL is.
func next(from *url.URL, resp *http.Response) (*url.URL, error) {
	loc := resp.Header.Get("Location")
	if loc == "" || len(loc) > MaxURLBytes {
		return nil, &URLError{"the redirect names no usable target"}
	}
	ref, err := url.Parse(loc)
	if err != nil {
		return nil, &URLError{"the redirect names no usable target"}
	}
	return normalize(from.ResolveReference(ref))
}

// robotsFor is the robots.txt answer for u's scheme and host, fetched once
// per run.
func (f *fetcher) robotsFor(ctx context.Context, u *url.URL) (*robots, error) {
	key := hostKey(u)
	if r, ok := f.robots[key]; ok {
		return r, nil
	}
	r, err := f.fetchRobots(ctx, &url.URL{Scheme: u.Scheme, Host: u.Host, Path: "/robots.txt"})
	if err != nil {
		return nil, err
	}
	f.robots[key] = r
	return r, nil
}

func (f *fetcher) fetchRobots(ctx context.Context, u *url.URL) (*robots, error) {
	for hop := 0; ; hop++ {
		f.pause(ctx, u, 0)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		resp, done, err := f.get(ctx, u, nil)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return &robots{refused: "its robots.txt could not be fetched (" + f.failure(err) + "), so the host is skipped for this run"}, nil
		}
		status := resp.StatusCode
		switch {
		case isRedirect(status):
			target, err := next(u, resp)
			done()
			if err != nil || hop >= MaxRedirects {
				// A robots.txt that cannot be reached is one that is not
				// there.
				return &robots{}, nil
			}
			u = target
			continue
		case status >= 200 && status < 300:
			data, err := io.ReadAll(io.LimitReader(resp.Body, maxRobotsBytes))
			done()
			if err != nil && len(data) == 0 {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return &robots{refused: "its robots.txt could not be read (" + f.failure(err) + "), so the host is skipped for this run"}, nil
			}
			return parseRobots(data), nil
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			done()
			return &robots{refused: fmt.Sprintf("its robots.txt answered %d, which is not permission, so nothing is fetched from the host in this run", status)}, nil
		case status >= 500 || status == http.StatusTooManyRequests:
			done()
			return &robots{refused: fmt.Sprintf("its robots.txt answered %d, so the host is skipped for this run", status)}, nil
		default:
			done()
			return &robots{}, nil
		}
	}
}

// validHeader reports whether v can be recorded and sent back as a header
// value: printable ASCII of a modest length.
func validHeader(v string) bool {
	if v == "" || len(v) > 512 {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x20 || v[i] > 0x7e {
			return false
		}
	}
	return true
}

// page fetches one page. etag and lastModified, when given, make the request
// conditional. The error is only the end of the run: every other failure is
// a fetched of kind fetchFailed, with a reason.
func (f *fetcher) page(ctx context.Context, raw, etag, lastModified string) (fetched, error) {
	u, err := parseURL(raw)
	if err != nil {
		return fetched{reason: err.Error()}, nil
	}
	header := map[string]string{"Accept": "text/html, application/xhtml+xml"}
	if validHeader(etag) {
		header["If-None-Match"] = etag
	}
	if validHeader(lastModified) {
		header["If-Modified-Since"] = lastModified
	}
	for hop := 0; ; hop++ {
		if err := ctx.Err(); err != nil {
			return fetched{}, err
		}
		rb, err := f.robotsFor(ctx, u)
		if err != nil {
			return fetched{}, err
		}
		if rb.refused != "" {
			return fetched{reason: rb.refused}, nil
		}
		if !rb.allowed(u) {
			where := ""
			if hop > 0 {
				where = " for the redirect target " + u.String()
			}
			return fetched{reason: "robots.txt disallows it" + where}, nil
		}
		f.pause(ctx, u, rb.delay)
		if err := ctx.Err(); err != nil {
			return fetched{}, err
		}
		resp, done, err := f.get(ctx, u, header)
		if err != nil {
			if ctx.Err() != nil {
				return fetched{}, ctx.Err()
			}
			return fetched{reason: f.failure(err)}, nil
		}
		status := resp.StatusCode
		switch {
		case isRedirect(status):
			target, err := next(u, resp)
			done()
			if err != nil {
				return fetched{status: status, reason: err.Error()}, nil
			}
			if hop >= MaxRedirects {
				return fetched{status: status, reason: fmt.Sprintf("it redirects more than %d times", MaxRedirects)}, nil
			}
			if hostKey(target) != hostKey(u) {
				// What one site sent to recognise its page is not sent to
				// another.
				delete(header, "If-None-Match")
				delete(header, "If-Modified-Since")
			}
			u = target
			continue
		case status == http.StatusNotModified:
			done()
			return fetched{kind: fetchNotModified, final: u, status: status}, nil
		case status == http.StatusNotFound || status == http.StatusGone:
			done()
			return fetched{kind: fetchGone, final: u, status: status}, nil
		case status != http.StatusOK:
			done()
			return fetched{status: status, reason: fmt.Sprintf("the site answered %d", status)}, nil
		}
		ct := resp.Header.Get("Content-Type")
		media, _, _ := mime.ParseMediaType(ct)
		if media != "text/html" && media != "application/xhtml+xml" {
			done()
			if media == "" {
				media = "no content type"
			}
			return fetched{status: status, reason: "it is not an HTML page (" + oneLine(media, 60) + ")"}, nil
		}
		if resp.ContentLength > f.maxBody {
			done()
			return fetched{status: status, reason: f.tooLarge()}, nil
		}
		// The limit is on the bytes read, whatever length was declared, and
		// after any compression the transport undoes.
		body, err := io.ReadAll(io.LimitReader(resp.Body, f.maxBody+1))
		done()
		if int64(len(body)) > f.maxBody {
			return fetched{status: status, reason: f.tooLarge()}, nil
		}
		if err != nil {
			if ctx.Err() != nil {
				return fetched{}, ctx.Err()
			}
			return fetched{status: status, reason: f.failure(err)}, nil
		}
		out := fetched{kind: fetchPage, final: u, status: status, body: body, contentType: ct}
		if v := resp.Header.Get("ETag"); validHeader(v) {
			out.etag = v
		}
		if v := resp.Header.Get("Last-Modified"); validHeader(v) {
			out.lastModified = v
		}
		return out, nil
	}
}

func (f *fetcher) tooLarge() string {
	if f.maxBody == MaxBodyBytes {
		return "it is larger than 5 MiB"
	}
	return fmt.Sprintf("it is larger than %d bytes", f.maxBody)
}

// sameHost reports whether a link stays on the host of its page.
func sameHost(page, link *url.URL) bool {
	return strings.EqualFold(page.Host, link.Host)
}
