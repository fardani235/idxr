package httpapi_test

import (
	"slices"
	"testing"

	"idxr/internal/api/apitest"
	"idxr/internal/llm/llmtest"
)

// copiesOf is the copies of the duplicate document among the passages of
// a list in a document, by path.
func copiesOf(t *testing.T, doc map[string]any, key string) map[string]int {
	t.Helper()
	list, ok := doc[key].([]any)
	if !ok {
		t.Fatalf("no %s list: %v", key, doc)
	}
	out := map[string]int{}
	for _, item := range list {
		p, _ := item.(map[string]any)["path"].(string)
		if slices.Contains(apitest.DuplicateCopies, p) {
			out[p]++
		}
	}
	return out
}

// search-duplicate-suppression 3.1: over HTTP, one document in three
// formats is one source file and its copies are in dropped, with the
// document keys unchanged; a file filter selects a named copy; and an
// answer cites one copy.
func TestDuplicateFilesOverHTTP(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	d := apitest.New(t)
	d.WriteDuplicates()
	d.Configure(apitest.LocalChat(srv))
	svc := d.Service()
	d.Index(svc, "")
	s := serve(t, d, svc)

	doc := s.want(s.post("/v1/search", `{"question":"`+apitest.DuplicateQuestion+`"}`), 200, "").json(t)
	hits, dropped := copiesOf(t, doc, "hits"), copiesOf(t, doc, "dropped")
	if len(hits) != 1 {
		t.Fatalf("sources hold copies %v", hits)
	}
	for _, p := range apitest.DuplicateCopies {
		if hits[p] == 0 && dropped[p] == 0 {
			t.Fatalf("copy %s is neither a source nor dropped: %v %v", p, hits, dropped)
		}
	}
	if len(doc) != 5 {
		t.Fatalf("document keys: %v", doc)
	}

	r := s.want(s.post("/v1/search", `{"question":"file:\"doc.epub\" `+apitest.DuplicateQuestion+`"}`), 200, "").json(t)
	if got := copiesOf(t, r, "hits"); len(got) != 1 || got["doc.epub"] == 0 {
		t.Fatalf("filtered hits %v", got)
	}

	_, evs := s.stream("POST", "/v1/ask", `{"question":"what did the `+apitest.DuplicateQuestion+` decide?","stream":true}`)
	if len(evs) < 2 || evs[0].name != "retrieved" || evs[len(evs)-1].name != "done" {
		t.Fatalf("events: %s", names(evs))
	}
	if got := copiesOf(t, evs[0].data, "hits"); len(got) != 1 {
		t.Fatalf("the prompt holds copies %v", got)
	}
	var rep string
	for p := range copiesOf(t, evs[0].data, "hits") {
		rep = p
	}
	all := copiesOf(t, evs[0].data, "dropped")
	for p, n := range copiesOf(t, evs[0].data, "budget_dropped") {
		all[p] += n
	}
	for _, p := range apitest.DuplicateCopies {
		if p != rep && all[p] == 0 {
			t.Fatalf("copy %s was not dropped: %v", p, all)
		}
	}
	if got := copiesOf(t, evs[len(evs)-1].data, "citations"); len(got) > 1 || (len(got) == 1 && got[rep] == 0) {
		t.Fatalf("citations name copies %v, representative %s", got, rep)
	}
}
