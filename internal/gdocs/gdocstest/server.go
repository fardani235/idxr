// Package gdocstest is a fake Google for tests: the consent page, the token
// endpoint, and the Drive calls the Google Docs and Drive PDFs sources make.
package gdocstest

import (
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"idxr/internal/gdocs"
)

// The MIME type of a Google Doc, of a Google Sheet, and of a PDF.
const (
	DocMime   = "application/vnd.google-apps.document"
	SheetMime = "application/vnd.google-apps.spreadsheet"
	PDFMime   = "application/pdf"
)

// The credentials the fake accepts.
const (
	ClientID     = "1234-test.apps.googleusercontent.com"
	ClientSecret = "GOCSPX-client-secret-VALUE"
	RefreshToken = "1//refresh-token-VALUE"
)

// Doc is one file in the fake Drive.
type Doc struct {
	ID       string
	Name     string
	Modified string
	Body     string
	Link     string // empty means the usual link
	Parents  []string
	Mime     string // empty means a Google Doc
	Trashed  bool
	// Shared says the file is owned by someone else.
	Shared bool
	// Size and MD5 replace what the listing says of a file with content,
	// which is otherwise measured from Body. NoChecksum leaves both out.
	Size       string
	MD5        string
	NoChecksum bool
}

// PDF is an owned PDF in the root with this content.
func PDF(id, name, body string) Doc {
	return Doc{ID: id, Name: name, Modified: "2026-01-02T03:04:05.000Z", Body: body, Parents: []string{"root-id"}, Mime: PDFMime}
}

// Folder is one folder in the fake Drive.
type Folder struct {
	Name    string
	Parents []string
}

// Request is one request the fake received.
type Request struct {
	Method string
	Path   string
	Query  url.Values
	Form   url.Values
	Auth   string
}

// Server is the fake. Its fields may be changed between two runs.
type Server struct {
	*httptest.Server

	mu sync.Mutex
	// Docs are the files, listed in the order of Order.
	Docs    map[string]*Doc
	Order   []string
	Folders map[string]Folder
	// RootID is the ID of My Drive.
	RootID string
	// Email is the address about.get names.
	Email string
	// PageSize is the number of files in one listing page; 0 is all.
	PageSize int
	// IgnoreQuery makes the listing return every file, as a server that
	// did not honor the query would.
	IgnoreQuery bool
	// Incomplete makes the listing say its search was not complete.
	Incomplete bool
	// Deny makes the consent page answer as a person who refused.
	Deny bool
	// WrongState makes the consent page send back another state.
	WrongState bool
	// NoRefreshToken makes the code exchange return no refresh token, and
	// Scope replaces the scope it names.
	NoRefreshToken bool
	Scope          string
	// Refresh is the refresh token the fake accepts and issues.
	Refresh string
	// Before, when set, sees every request first. It returns true when it
	// answered.
	Before func(w http.ResponseWriter, r *http.Request) bool

	requests  []Request
	access    map[string]bool
	issued    int
	challenge string
	redirect  string
	authQuery url.Values
}

// New starts a fake with an empty Drive.
func New(t testing.TB) *Server {
	s := &Server{Docs: map[string]*Doc{}, Folders: map[string]Folder{}, RootID: "root-id", Email: "person@gmail.com",
		Refresh: RefreshToken, access: map[string]bool{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Server.Close)
	return s
}

// Endpoints are the addresses of the fake.
func (s *Server) Endpoints() gdocs.Endpoints {
	return gdocs.Endpoints{AuthURL: s.URL + "/auth", TokenURL: s.URL + "/token", DriveURL: s.URL + "/drive/v3"}
}

// Lock runs fn with the fake's fields held.
func (s *Server) Lock(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn()
}

// Put adds or replaces a file.
func (s *Server) Put(d Doc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.Docs[d.ID]; !ok {
		s.Order = append(s.Order, d.ID)
	}
	s.Docs[d.ID] = &d
}

// Remove deletes a file.
func (s *Server) Remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.Docs, id)
	for i, o := range s.Order {
		if o == id {
			s.Order = append(s.Order[:i], s.Order[i+1:]...)
			break
		}
	}
}

// Requests are the requests received so far.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// Count is the number of requests whose path ends in suffix.
func (s *Server) Count(suffix string) int {
	n := 0
	for _, r := range s.Requests() {
		if strings.HasSuffix(r.Path, suffix) {
			n++
		}
	}
	return n
}

// Reset forgets the requests received so far.
func (s *Server) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = nil
}

// AuthQuery is the query of the last request for the consent page.
func (s *Server) AuthQuery() url.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.authQuery
}

// Revoke makes the fake refuse every access token it issued.
func (s *Server) Revoke() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.access = map[string]bool{}
}

// Browser is a browser that opens the consent page and follows the
// redirect it answers with, as a person who consents does.
func (s *Server) Browser() func(target string) error {
	return func(target string) error {
		go func() {
			resp, err := http.Get(target)
			if err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}
}

// Error writes a Drive error document.
func Error(w http.ResponseWriter, status int, reason, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{
		"code": status, "message": message, "errors": []map[string]string{{"reason": reason, "message": message}},
	}})
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	s.mu.Lock()
	s.requests = append(s.requests, Request{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Form: r.PostForm,
		Auth: r.Header.Get("Authorization")})
	before := s.Before
	s.mu.Unlock()
	if before != nil && before(w, r) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case r.URL.Path == "/auth":
		s.auth(w, r)
	case r.URL.Path == "/token":
		s.token(w, r)
	case strings.HasPrefix(r.URL.Path, "/drive/v3/"):
		if !s.access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")] {
			Error(w, http.StatusUnauthorized, "authError", "Invalid Credentials")
			return
		}
		s.drive(w, r, strings.TrimPrefix(r.URL.Path, "/drive/v3/"))
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) auth(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.authQuery = q
	s.challenge, s.redirect = q.Get("code_challenge"), q.Get("redirect_uri")
	back := url.Values{"state": {q.Get("state")}}
	if s.WrongState {
		back.Set("state", "another-state")
	}
	if s.Deny {
		back.Set("error", "access_denied")
	} else {
		back.Set("code", "the-code")
	}
	http.Redirect(w, r, s.redirect+"?"+back.Encode(), http.StatusFound)
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	refuse := func(code string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		// A real endpoint does not echo a secret. This one does, so a test
		// can prove a message is scrubbed.
		json.NewEncoder(w).Encode(map[string]string{"error": code,
			"error_description": "refused " + r.PostForm.Get("client_secret") + " " + r.PostForm.Get("refresh_token")})
	}
	if r.Method != http.MethodPost || r.PostForm.Get("client_id") != ClientID {
		refuse("invalid_client")
		return
	}
	if r.PostForm.Get("client_secret") != ClientSecret {
		refuse("invalid_client")
		return
	}
	out := map[string]any{"token_type": "Bearer", "expires_in": 3600}
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if r.PostForm.Get("code") != "the-code" || r.PostForm.Get("redirect_uri") != s.redirect ||
			base64.RawURLEncoding.EncodeToString(sum[:]) != s.challenge {
			refuse("invalid_grant")
			return
		}
		if !s.NoRefreshToken {
			out["refresh_token"] = s.Refresh
		}
		scope := s.Scope
		if scope == "" {
			scope = gdocs.Scope
		}
		out["scope"] = scope
	case "refresh_token":
		if r.PostForm.Get("refresh_token") != s.Refresh {
			refuse("invalid_grant")
			return
		}
	default:
		refuse("unsupported_grant_type")
		return
	}
	s.issued++
	access := "access-token-" + strconv.Itoa(s.issued)
	s.access[access] = true
	out["access_token"] = access
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

func (s *Server) drive(w http.ResponseWriter, r *http.Request, path string) {
	write := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	switch {
	case path == "about":
		write(map[string]any{"user": map[string]string{"emailAddress": s.Email}})
	case path == "files":
		s.list(w, r, write)
	case strings.HasSuffix(path, "/export"):
		d := s.Docs[strings.TrimSuffix(strings.TrimPrefix(path, "files/"), "/export")]
		if d == nil {
			Error(w, http.StatusNotFound, "notFound", "File not found")
			return
		}
		w.Header().Set("Content-Type", r.URL.Query().Get("mimeType"))
		fmt.Fprint(w, d.Body)
	case strings.HasPrefix(path, "files/") && r.URL.Query().Get("alt") == "media":
		d := s.Docs[strings.TrimPrefix(path, "files/")]
		if d == nil || d.Mime == "" || d.Mime == DocMime {
			// Drive refuses to download a Google Doc: it has to be exported.
			Error(w, http.StatusForbidden, "fileNotDownloadable", "Only files with binary content can be downloaded")
			return
		}
		w.Header().Set("Content-Type", d.Mime)
		fmt.Fprint(w, d.Body)
	case strings.HasPrefix(path, "files/"):
		id := strings.TrimPrefix(path, "files/")
		if id == "root" {
			id = s.RootID
		}
		if id == s.RootID {
			write(map[string]any{"id": id, "name": "My Drive"})
			return
		}
		f, ok := s.Folders[id]
		if !ok {
			Error(w, http.StatusNotFound, "notFound", "File not found")
			return
		}
		write(map[string]any{"id": id, "name": f.Name, "parents": f.Parents})
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) list(w http.ResponseWriter, r *http.Request, write func(any)) {
	files := []map[string]any{}
	ids := append([]string(nil), s.Order...)
	if len(ids) != len(s.Docs) {
		ids = ids[:0]
		for id := range s.Docs {
			ids = append(ids, id)
		}
		sort.Strings(ids)
	}
	// The query names the one kind it asks for.
	want := DocMime
	if strings.Contains(r.URL.Query().Get("q"), "mimeType='"+PDFMime+"'") {
		want = PDFMime
	}
	checksums := strings.Contains(r.URL.Query().Get("fields"), "md5Checksum")
	for _, id := range ids {
		d := s.Docs[id]
		mime := d.Mime
		if mime == "" {
			mime = DocMime
		}
		if !s.IgnoreQuery && (mime != want || d.Trashed || d.Shared) {
			continue
		}
		link := d.Link
		if link == "" {
			link = "https://docs.google.com/document/d/" + d.ID + "/edit?usp=drivesdk"
		}
		f := map[string]any{"id": d.ID, "name": d.Name, "mimeType": mime, "modifiedTime": d.Modified,
			"webViewLink": link, "parents": d.Parents, "trashed": d.Trashed, "ownedByMe": !d.Shared}
		if checksums && mime != DocMime && !d.NoChecksum {
			sum := md5.Sum([]byte(d.Body))
			f["size"], f["md5Checksum"] = strconv.Itoa(len(d.Body)), hex.EncodeToString(sum[:])
			if d.Size != "" {
				f["size"] = d.Size
			}
			if d.MD5 != "" {
				f["md5Checksum"] = d.MD5
			}
		}
		files = append(files, f)
	}
	start, _ := strconv.Atoi(r.URL.Query().Get("pageToken"))
	out := map[string]any{"incompleteSearch": s.Incomplete}
	end := len(files)
	if s.PageSize > 0 && start+s.PageSize < end {
		end = start + s.PageSize
		out["nextPageToken"] = strconv.Itoa(end)
	}
	if start > len(files) {
		start = len(files)
	}
	out["files"] = files[start:end]
	write(out)
}
