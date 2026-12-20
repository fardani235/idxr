package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"idxr/internal/api"
)

// A handler that fails unexpectedly is answered with an internal error that
// says nothing about the request, and is logged with its status; when part
// of a response was already written, the connection is ended.
func TestHandlerFailure(t *testing.T) {
	svc := api.New(api.Options{ConfigPath: t.TempDir() + "/config.json", CacheBase: t.TempDir(), StateDir: t.TempDir()})
	defer svc.Close()
	var log bytes.Buffer
	s := NewServer(svc, "token", 4321, &log)
	s.mux.HandleFunc("GET /v1/fail", func(http.ResponseWriter, *http.Request) { panic("the question was: secret words") })
	s.mux.HandleFunc("GET /v1/fail-late", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"partial":`))
		panic("the question was: secret words")
	})
	get := func(path string) (rec *httptest.ResponseRecorder, aborted bool) {
		req := httptest.NewRequest("GET", "http://127.0.0.1:4321"+path, nil)
		req.Header.Set("Authorization", "Bearer token")
		rec = httptest.NewRecorder()
		defer func() {
			if v := recover(); v != nil {
				if v != http.ErrAbortHandler {
					t.Fatalf("the handler panicked with %v", v)
				}
				aborted = true
			}
		}()
		s.ServeHTTP(rec, req)
		return rec, false
	}
	rec, aborted := get("/v1/fail")
	var doc api.ErrorDocument
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); aborted || err != nil || rec.Code != 500 || doc.Error.Code != api.CodeInternal ||
		strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("a failed handler: aborted %v, %d %s", aborted, rec.Code, rec.Body.String())
	}
	if _, aborted = get("/v1/fail-late"); !aborted {
		t.Fatal("a handler that failed after it wrote did not end the connection")
	}
	got := log.String()
	if strings.Contains(got, "secret") || !strings.Contains(got, "GET /v1/fail 500 ") || !strings.Contains(got, "GET /v1/fail-late 500 ") {
		t.Fatalf("the log:\n%s", got)
	}
}
