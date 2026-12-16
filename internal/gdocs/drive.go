package gdocs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// listQuery selects the Google Docs the user owns that are not trashed.
// Shared drives are left out by not asking for them: the default corpus is
// the user's own.
const listQuery = "mimeType='" + docMime + "' and trashed=false and 'me' in owners"

// listFields are the fields of a listing page the sync needs, and no more.
const listFields = "nextPageToken,incompleteSearch,files(id,name,mimeType,modifiedTime,webViewLink,parents,trashed,ownedByMe)"

// The reasons Drive gives with a 403 that are a rate limit, and the one of
// a document over the export size ceiling.
var rateLimitReasons = map[string]bool{"rateLimitExceeded": true, "userRateLimitExceeded": true}

const tooLargeReason = "exportSizeLimitExceeded"

// apiError is an answer of Drive that is not the one asked for.
type apiError struct {
	Status int
	// Reason is the first reason Drive named, such as rateLimitExceeded.
	Reason string
	// Message is Drive's own text, cleaned and bounded.
	Message string
	// RateLimited says the answer was a rate limit and every attempt was
	// used.
	RateLimited bool
}

func (e *apiError) Error() string {
	text := fmt.Sprintf("Drive answered %d", e.Status)
	if e.Reason != "" {
		text += " (" + e.Reason + ")"
	}
	if e.Message != "" {
		text += ": " + e.Message
	}
	return text
}

// transient reports whether the same request may succeed on a later run
// without anything changing: a rate limit or a server error.
func (e *apiError) transient() bool { return e.RateLimited || e.Status >= 500 }

// errTooLarge says a document is over the export size ceiling.
var errTooLarge = errors.New("the document is over the export size ceiling of 10 MB")

// netError is a request that got no answer.
type netError struct{ err error }

func (e *netError) Error() string { return "Drive could not be reached: " + e.err.Error() }
func (e *netError) Unwrap() error { return e.err }

// drive is the Drive API as the source uses it: five calls.
type drive struct {
	base   string
	client *http.Client
	// token returns an access token; with force it gets a new one first.
	token func(ctx context.Context, force bool) (string, error)
	// scrub removes every secret from a text.
	scrub     func(string) string
	wait      func(ctx context.Context, d time.Duration) error
	jitter    func() float64
	userAgent string
}

// newClient is an HTTP client for the token endpoint and Drive: it follows
// no redirect, so a token is never sent anywhere else, and it bounds the
// response header.
func newClient(transport http.RoundTripper) *http.Client {
	return newClientWithTimeout(transport, RequestTimeout)
}

// newClientWithTimeout is newClient with timeout for the whole request and
// for the response header when the default transport is used. A custom
// transport is kept as it is.
func newClientWithTimeout(transport http.RoundTripper, timeout time.Duration) *http.Client {
	if transport == nil {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.MaxResponseHeaderBytes = maxHeaderBytes
		t.ResponseHeaderTimeout = timeout
		transport = t
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func newDrive(base string, client *http.Client, version string, wait func(context.Context, time.Duration) error,
	token func(context.Context, bool) (string, error), scrub func(string) string) *drive {
	if wait == nil {
		wait = sleep
	}
	if scrub == nil {
		scrub = func(s string) string { return s }
	}
	if version == "" {
		version = "dev"
	}
	return &drive{base: base, client: client, token: token, scrub: scrub, wait: wait, jitter: rand.Float64,
		userAgent: "idxr/" + version + " (google docs source)"}
}

// backoff is the wait before attempt number n (from 1) is sent again: one
// second doubled each time, with up to as much again added at random, and
// never more than MaxBackoff. A Retry-After the server gave is obeyed up to
// the same bound.
func (d *drive) backoff(n int, retryAfter time.Duration) time.Duration {
	wait := time.Second << (n - 1)
	wait += time.Duration(d.jitter() * float64(wait))
	if retryAfter > wait {
		wait = retryAfter
	}
	return min(wait, MaxBackoff)
}

// retryAfter reads a Retry-After header: a number of seconds or a date.
func retryAfter(h http.Header, now time.Time) (time.Duration, bool) {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0, false
	}
	if n, err := strconv.Atoi(v); err == nil {
		if n < 0 {
			n = 0
		}
		return time.Duration(min(n, int(MaxBackoff/time.Second))) * time.Second, true
	}
	if t, err := http.ParseTime(v); err == nil {
		return max(t.Sub(now), 0), true
	}
	// A header that cannot be read still says the server asked for a wait.
	return 0, true
}

// get sends one GET and returns the body of a 200, at most limit bytes. A
// 401 gets one new token and one more attempt. A 429, a 403 that names a
// rate limit or carries Retry-After, and a server error are sent again
// after a wait, within MaxAttempts; any other answer is returned at once.
func (d *drive) get(ctx context.Context, path string, query url.Values, limit int64) ([]byte, error) {
	var body []byte
	err := d.request(ctx, d.client, path, query, func(r io.Reader) error {
		var err error
		body, err = d.readBody(ctx, r, limit)
		return err
	})
	if err != nil {
		return nil, err
	}
	return body, nil
}

// readBody reads the body of a 200, at most limit bytes; a longer one is
// errTooLarge.
func (d *drive) readBody(ctx context.Context, r io.Reader, limit int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, d.readError(ctx, err)
	}
	if int64(len(body)) > limit {
		return nil, errTooLarge
	}
	return body, nil
}

// readError is a body that could not be read to its end: the run was
// stopped, or Drive stopped answering. Its text holds no secret.
func (d *drive) readError(ctx context.Context, err error) error {
	if cerr := ctx.Err(); cerr != nil {
		return cerr
	}
	return &netError{errors.New(oneLine(d.scrub(err.Error()), maxErrorRunes))}
}

// request sends one GET with client and hands the body of a 200 to ok,
// whose error is the request's. The rules of get apply: a 401 gets one new
// token and one more attempt; a 429, a 403 that names a rate limit or
// carries Retry-After, and a server error are sent again after a wait,
// within MaxAttempts; any other answer is returned at once.
func (d *drive) request(ctx context.Context, client *http.Client, path string, query url.Values, ok func(io.Reader) error) error {
	target := d.base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	refreshed := false
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		token, err := d.token(ctx, false)
		if err != nil {
			return err
		}
		body, status, header, err := d.send(ctx, client, target, token, ok)
		if err != nil {
			return err
		}
		if status == http.StatusOK {
			return nil
		}
		api := d.apiError(status, body)
		if status == http.StatusUnauthorized {
			if refreshed {
				return &GrantError{Reason: api.Reason}
			}
			refreshed = true
			if _, err := d.token(ctx, true); err != nil {
				return err
			}
			attempt--
			continue
		}
		after, asked := retryAfter(header, time.Now())
		limited := status == http.StatusTooManyRequests ||
			(status == http.StatusForbidden && (rateLimitReasons[api.Reason] || asked))
		if !limited && status < 500 {
			if status == http.StatusForbidden && api.Reason == tooLargeReason {
				return errTooLarge
			}
			return api
		}
		if attempt >= MaxAttempts {
			api.RateLimited = limited
			return api
		}
		if err := d.wait(ctx, d.backoff(attempt, after)); err != nil {
			return err
		}
	}
}

// send makes one request. The body of a 200 goes to ok, whose error is
// returned; the body of an error answer is read to at most maxMetaBytes.
func (d *drive) send(ctx context.Context, client *http.Client, target, token string, ok func(io.Reader) error) (body []byte, status int, header http.Header, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", d.userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, nil, d.readError(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ = io.ReadAll(io.LimitReader(resp.Body, maxMetaBytes))
		return body, resp.StatusCode, resp.Header, nil
	}
	if err := ok(resp.Body); err != nil {
		return nil, 0, nil, err
	}
	return nil, resp.StatusCode, resp.Header, nil
}

// apiError reads Drive's error document. What it says is cleaned, bounded,
// and scrubbed of every secret before it can reach a message.
func (d *drive) apiError(status int, body []byte) *apiError {
	var doc struct {
		Error struct {
			Message string `json:"message"`
			Status  string `json:"status"`
			Errors  []struct {
				Reason string `json:"reason"`
			} `json:"errors"`
		} `json:"error"`
	}
	out := &apiError{Status: status}
	if json.Unmarshal(body, &doc) != nil {
		return out
	}
	if len(doc.Error.Errors) > 0 {
		out.Reason = doc.Error.Errors[0].Reason
	}
	if out.Reason == "" {
		out.Reason = doc.Error.Status
	}
	// Scrubbed before it is cut: a cut inside a secret would leave a part
	// of it that no longer matches.
	out.Reason = oneLine(d.scrub(out.Reason), 60)
	out.Message = oneLine(d.scrub(doc.Error.Message), 200)
	return out
}

// driveFile is one entry of a listing, or a folder.
type driveFile struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	MimeType     string   `json:"mimeType"`
	ModifiedTime string   `json:"modifiedTime"`
	WebViewLink  string   `json:"webViewLink"`
	Parents      []string `json:"parents"`
	Trashed      bool     `json:"trashed"`
	OwnedByMe    *bool    `json:"ownedByMe"`
	// Size and MD5 are given for a file with content, such as a PDF, and
	// only when asked for.
	Size string `json:"size"`
	MD5  string `json:"md5Checksum"`
}

// firstParent is the parent the folder path is built from: the first ID in
// sorted order, so a document with several parents has one path on every
// run. It is "" for a document with no parent Drive names.
func (f driveFile) firstParent() string {
	var ids []string
	for _, p := range f.Parents {
		if documentID.MatchString(p) {
			ids = append(ids, p)
		}
	}
	if len(ids) == 0 {
		return ""
	}
	sort.Strings(ids)
	return ids[0]
}

// listPage is one page of the listing.
type listPage struct {
	// Files is nil when the answer holds no list at all, which is not an
	// empty listing: nothing may be removed by it.
	Files            *[]driveFile `json:"files"`
	NextPageToken    string       `json:"nextPageToken"`
	IncompleteSearch bool         `json:"incompleteSearch"`
}

// list reads one page of a listing: query selects the files, and fields
// are the fields asked for.
func (d *drive) list(ctx context.Context, query, fields, pageToken string) (listPage, error) {
	q := url.Values{"q": {query}, "fields": {fields}, "pageSize": {strconv.Itoa(pageSize)}}
	if pageToken != "" {
		q.Set("pageToken", pageToken)
	}
	var page listPage
	body, err := d.get(ctx, "/files", q, maxListBytes)
	if errors.Is(err, errTooLarge) {
		return page, errors.New("a page of the Drive listing is larger than this tool reads")
	}
	if err != nil {
		return page, err
	}
	if err := json.Unmarshal(body, &page); err != nil || page.Files == nil {
		return page, errors.New("a page of the Drive listing is not the file list Drive sends")
	}
	return page, nil
}

// file reads the name and the parents of a folder, by ID or by the alias
// root.
func (d *drive) file(ctx context.Context, id string) (driveFile, error) {
	var f driveFile
	body, err := d.get(ctx, "/files/"+url.PathEscape(id), url.Values{"fields": {"id,name,parents"}}, maxMetaBytes)
	if errors.Is(err, errTooLarge) {
		return f, errors.New("Drive's answer about a folder is larger than this tool reads")
	}
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(body, &f); err != nil {
		return f, errors.New("Drive's answer about a folder is not the JSON document Drive sends")
	}
	return f, nil
}

// export reads a document as Markdown. A document over the export size
// ceiling is errTooLarge.
func (d *drive) export(ctx context.Context, id string) ([]byte, error) {
	return d.get(ctx, "/files/"+url.PathEscape(id)+"/export", url.Values{"mimeType": {exportMime}}, MaxExportBytes)
}

// about reads the email address of the account the token is for. It is ""
// when Drive names none.
func (d *drive) about(ctx context.Context) (string, error) {
	body, err := d.get(ctx, "/about", url.Values{"fields": {"user(emailAddress)"}}, maxMetaBytes)
	if errors.Is(err, errTooLarge) {
		return "", errors.New("Drive's answer about the account is larger than this tool reads")
	}
	if err != nil {
		return "", err
	}
	var doc struct {
		User struct {
			EmailAddress string `json:"emailAddress"`
		} `json:"user"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", errors.New("Drive's answer about the account is not the JSON document Drive sends")
	}
	return strings.TrimSpace(doc.User.EmailAddress), nil
}
