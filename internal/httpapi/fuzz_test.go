package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"idxr/internal/api"
	"idxr/internal/api/apitest"
	"idxr/internal/httpapi"
)

// FuzzRequestBody: whatever bytes a body holds, every POST route answers
// with a document, never with a failure of the server, and does nothing: the
// desk has no configuration, so a request that passes every check is not
// found, and nothing is created.
func FuzzRequestBody(f *testing.F) {
	for _, seed := range []string{
		``, `{}`, `{"question":"what is the floor?"}`, `{"question":"q","stream":true}`, `{"question":"q","session":"new"}`,
		`{"question":"kind:pdf q","workspace":"notes"}`, `{"path":"a.md","first_line":1,"last_line":2}`, `{"folder":"/"}`,
		`{"session":"20260101T000000-abcdef","exchange":1,"citation":0}`, `{"question":"\u0000‮"}`, `[1,2]`, `{"question":`,
		`{"question":"q"}{"question":"r"}`, "{\"question\":\"\xff\"}", `{"exchange":1e99}`, `{"page":-1,"path":"x"}`,
	} {
		f.Add([]byte(seed))
	}
	d := apitest.New(f)
	svc := api.New(d.Options())
	f.Cleanup(func() { svc.Close() })
	server := httpapi.NewServer(svc, testToken, 4321, nil)
	routes := []string{"/v1/search", "/v1/ask", "/v1/citation", "/v1/estimate", "/v1/index", "/v1/index/cancel", "/v1/bookmarks"}
	before := apitest.Tree(f, d.Base)

	f.Fuzz(func(t *testing.T, body []byte) {
		for _, route := range routes {
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:4321"+route, strings.NewReader(string(body)))
			req.Header.Set("Authorization", "Bearer "+testToken)
			rec := httptest.NewRecorder()
			server.ServeHTTP(rec, req)
			if rec.Code != 400 && rec.Code != 404 {
				t.Fatalf("%s answered %d to %q: %s", route, rec.Code, body, rec.Body.String())
			}
			var doc api.ErrorDocument
			if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil || doc.Error.Code == "" || doc.Error.Message == "" || doc.Error.Details == nil {
				t.Fatalf("%s answered %q with something that is not an error document: %s", route, body, rec.Body.String())
			}
			if doc.Error.Code != api.CodeBadRequest && doc.Error.Code != api.CodeNotFound {
				t.Fatalf("%s: code %s", route, doc.Error.Code)
			}
			if strings.ContainsAny(doc.Error.Message, "\n\r\x1b\x00") {
				t.Fatalf("%s: message %q", route, doc.Error.Message)
			}
		}
	})
	after := apitest.Tree(f, d.Base)
	if len(after) != len(before) {
		f.Fatalf("the requests created something:\n%v\n%v", before, after)
	}
}

// FuzzRequestLine: whatever the path, the query, the Host, and the bearer,
// the server answers with a document and a status of the contract, and a
// request without the right Host and token reaches no route.
func FuzzRequestLine(f *testing.F) {
	f.Add("/v1/health", "", "127.0.0.1:4321", "Bearer "+testToken)
	f.Add("/v1/workspaces", "folder=x", "localhost:4321", "Bearer "+testToken)
	f.Add("/v1/sessions/../../x", "all=true", "[::1]:4321", "bearer x")
	f.Add("/v1/sessions/20260101T000000-abcdef/markdown", "workspace=a&workspace=b", "attacker.example", "")
	f.Add("/v1/bookmarks/x/1/2", "%zz", "127.0.0.1:4321", "Basic x")
	f.Add("//v1//health", "", "127.0.0.1", "Bearer")
	d := apitest.New(f)
	svc := api.New(d.Options())
	f.Cleanup(func() { svc.Close() })
	server := httpapi.NewServer(svc, testToken, 4321, nil)
	hosts := map[string]bool{"127.0.0.1:4321": true, "localhost:4321": true, "[::1]:4321": true}

	f.Fuzz(func(t *testing.T, path, query, host, auth string) {
		if !strings.HasPrefix(path, "/") || strings.ContainsAny(path+query, " \x00\r\n#?") || strings.ContainsAny(host+auth, "\r\n\x00") {
			t.Skip()
		}
		for _, method := range []string{"GET", "DELETE", "OPTIONS"} {
			req := httptest.NewRequest(method, "http://127.0.0.1:4321/", nil)
			req.URL.Path, req.URL.RawQuery, req.Host = path, query, host
			if auth != "" {
				req.Header.Set("Authorization", auth)
			}
			rec := httptest.NewRecorder()
			server.ServeHTTP(rec, req)
			switch rec.Code {
			case 200, 204, 400, 401, 404, 405:
			default:
				t.Fatalf("%s %q?%q answered %d: %s", method, path, query, rec.Code, rec.Body.String())
			}
			for name := range rec.Header() {
				if strings.HasPrefix(strings.ToLower(name), "access-control-") {
					t.Fatalf("a response carries %s", name)
				}
			}
			okHost := hosts[strings.ToLower(host)]
			okAuth := strings.HasPrefix(strings.ToLower(auth), "bearer ") && strings.TrimLeft(auth[7:], " ") == testToken
			health := method == "GET" && path == "/v1/health"
			switch {
			case !okHost && rec.Code != 400:
				t.Fatalf("Host %q was answered with %d", host, rec.Code)
			case okHost && method == "OPTIONS" && rec.Code != 405:
				t.Fatalf("OPTIONS was answered with %d", rec.Code)
			case okHost && method != "OPTIONS" && !okAuth && !health && rec.Code != 401:
				t.Fatalf("%s %q with the bearer %q was answered with %d", method, path, auth, rec.Code)
			}
			if rec.Code >= 400 {
				var doc api.ErrorDocument
				if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil || doc.Error.Code == "" {
					t.Fatalf("%d is not an error document: %s", rec.Code, rec.Body.String())
				}
			}
		}
	})
}
