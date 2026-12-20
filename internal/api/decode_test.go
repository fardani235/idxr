package api

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

// local-api-mcp 1.1: one decoder for a body and for tool arguments. It takes
// one JSON object whose keys are the request's fields, and nothing else.
func TestDecode(t *testing.T) {
	type request struct {
		Workspace string `json:"workspace"`
		Question  string `json:"question"`
		Stream    bool   `json:"stream"`
		Page      *int   `json:"page"`
		Exchange  int    `json:"exchange"`
	}
	ok := []string{
		``, `  `, `{}`, ` {"question":"q"} `, `{"question":"q","workspace":"w","stream":true,"page":3}`,
		`{"page":null}`, "{\"question\":\"a\\nb\"}\n",
	}
	for _, body := range ok {
		var r request
		if fail := Decode([]byte(body), &r); fail != nil {
			t.Errorf("%q refused: %v", body, fail)
		}
	}
	var r request
	if fail := Decode([]byte(`{"question":"q","page":0}`), &r); fail != nil || r.Question != "q" || r.Page == nil || *r.Page != 0 {
		t.Fatalf("decoded %+v, %v", r, fail)
	}

	bad := []struct{ name, body, field, say string }{
		{"unknown field", `{"question":"q","extra":1}`, "extra", "not known"},
		{"folder", `{"question":"q","folder":"/tmp"}`, "folder", "not a workspace"},
		{"folder in another case", `{"FOLDER":"/tmp"}`, "folder", "not a workspace"},
		{"trailing object", `{"question":"q"}{"question":"r"}`, "", "more than one"},
		{"trailing text", `{"question":"q"} x`, "", "more than one"},
		{"trailing brace", `{"question":"q"}}`, "", "more than one"},
		{"array", `[{"question":"q"}]`, "", "one JSON object"},
		{"string", `"question"`, "", "one JSON object"},
		{"null", `null`, "", "one JSON object"},
		{"number", `7`, "", "one JSON object"},
		{"not JSON", `{"question":`, "", "not valid JSON"},
		{"wrong type for a string", `{"question":7}`, "question", "a string"},
		{"wrong type for a number", `{"exchange":"7"}`, "exchange", "a whole number"},
		{"a fraction for a number", `{"exchange":1.5}`, "exchange", "a whole number"},
		{"wrong type for a pointer", `{"page":"3"}`, "page", "a whole number"},
		{"wrong type for a flag", `{"stream":"yes"}`, "stream", "true or false"},
		{"object for a string", `{"question":{"a":1}}`, "question", "a string"},
		{"not UTF-8", "{\"question\":\"\xff\"}", "", "UTF-8"},
		{"too large", `{"question":"` + strings.Repeat("x", MaxBodyBytes) + `"}`, "", "64 KiB"},
	}
	for _, c := range bad {
		var r request
		fail := Decode([]byte(c.body), &r)
		if fail == nil {
			t.Errorf("%s: accepted", c.name)
			continue
		}
		if fail.Code != CodeBadRequest || fail.Status() != 400 || !strings.Contains(fail.Message, c.say) {
			t.Errorf("%s: %v", c.name, fail)
		}
		if got, _ := fail.Details["field"].(string); got != c.field {
			t.Errorf("%s: field %q, want %q", c.name, got, c.field)
		}
	}
	// A body of exactly the bound is read.
	exact := `{"question":"` + strings.Repeat("x", MaxBodyBytes-len(`{"question":""}`)) + `"}`
	if len(exact) != MaxBodyBytes {
		t.Fatalf("fixture is %d bytes", len(exact))
	}
	if fail := Decode([]byte(exact), &r); fail != nil {
		t.Fatalf("a body of the bound was refused: %v", fail)
	}
	// The name of an unknown field is the caller's text: it is cleaned and
	// cut before it is shown, and a value is never quoted.
	var q request
	fail := Decode([]byte(`{"`+strings.Repeat("k", 500)+`\u001b[31m":"secret-value"}`), &q)
	if fail == nil || strings.Contains(fail.Message, "secret-value") || strings.Contains(fail.Message, "\x1b") || len(fail.Message) > 200 {
		t.Fatalf("unknown field message: %v", fail)
	}
}

// The error document always has the three keys, and details is an object.
func TestErrorDocument(t *testing.T) {
	for _, e := range []*Error{
		badRequest("m"), notFound("m", "workspace", "w"), conflict("m"), internal("m"),
		newError(CodeForbiddenEgress, "m"), newError(CodeNoIndex, "m"), newError(CodeBusy, "m"),
		newError(CodeModelUnavailable, "m"), newError(CodeTimeout, "m"), newError(CodeUnauthorized, "m"),
	} {
		data, err := json.Marshal(e.Document())
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]map[string]any
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		body := doc["error"]
		if len(doc) != 1 || len(body) != 3 || body["code"] != e.Code || body["message"] != "m" {
			t.Errorf("%s: %s", e.Code, data)
		}
		if _, ok := body["details"].(map[string]any); !ok {
			t.Errorf("%s: details is not an object: %s", e.Code, data)
		}
	}
	want := map[string]int{
		CodeBadRequest: 400, CodeUnauthorized: 401, CodeForbiddenEgress: 403, CodeNotFound: 404, CodeNoIndex: 404,
		CodeConflict: 409, CodeBusy: 429, CodeModelUnavailable: 503, CodeTimeout: 504, CodeInternal: 500, "anything": 500,
	}
	for code, status := range want {
		if got := (&Error{Code: code}).Status(); got != status {
			t.Errorf("%s: status %d, want %d", code, got, status)
		}
	}
}

// FuzzDecode: whatever the bytes, the decoder returns, never panics, and
// refuses with a bad request that is one clean, short line.
func FuzzDecode(f *testing.F) {
	for _, seed := range []string{
		``, `{}`, `{"question":"q"}`, `{"question":"q","folder":"x"}`, `{"a":{"b":[1,2,{"c":null}]}}`, `[`, `{"question":"q"}{}`,
		`{"page":1e400}`, `{"exchange":99999999999999999999}`, "{\"question\":\"\xff\"}", `{"question":"\ud800"}`, `{"":""}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var r struct {
			Workspace string  `json:"workspace"`
			Question  string  `json:"question"`
			Session   string  `json:"session"`
			Stream    bool    `json:"stream"`
			Path      string  `json:"path"`
			Kind      *string `json:"kind"`
			Page      *int    `json:"page"`
			Exchange  int     `json:"exchange"`
		}
		fail := Decode(data, &r)
		if fail == nil {
			if len(data) > MaxBodyBytes || !utf8.Valid(data) {
				t.Fatalf("accepted %d bytes that are over the bound or not text", len(data))
			}
			if !utf8.ValidString(r.Question) || !utf8.ValidString(r.Path) {
				t.Fatal("a decoded string is not UTF-8")
			}
			return
		}
		if fail.Code != CodeBadRequest {
			t.Fatalf("refused with %s", fail.Code)
		}
		if strings.ContainsAny(fail.Message, "\n\r\x1b\x00") || len(fail.Message) > 300 || !utf8.ValidString(fail.Message) {
			t.Fatalf("message %q", fail.Message)
		}
	})
}
