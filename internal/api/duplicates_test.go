package api_test

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"idxr/internal/api"
	"idxr/internal/api/apitest"
	"idxr/internal/config"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

func isCopy(path string) bool { return slices.Contains(apitest.DuplicateCopies, path) }

// copyFiles is the copies of the duplicate document among paths.
func copyFiles(paths []string) map[string]int {
	out := map[string]int{}
	for _, p := range paths {
		if isCopy(p) {
			out[p]++
		}
	}
	return out
}

func hitPaths(hits []api.HitDocument) []string {
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.Path
	}
	return out
}

func droppedPaths(dropped []api.DroppedDocument) []string {
	out := make([]string, len(dropped))
	for i, h := range dropped {
		out[i] = h.Path
	}
	return out
}

// checkOneCopyDoc checks a search document: the sources hold one copy, the
// other two are dropped, and the dropped set is in rank order.
func checkOneCopyDoc(t *testing.T, doc api.SearchDocument) string {
	t.Helper()
	hits := copyFiles(hitPaths(doc.Hits))
	if len(hits) != 1 {
		t.Fatalf("sources hold copies %v", hits)
	}
	var rep string
	for p := range hits {
		rep = p
	}
	dropped := copyFiles(droppedPaths(doc.Dropped))
	for _, p := range apitest.DuplicateCopies {
		if p != rep && dropped[p] == 0 {
			t.Fatalf("copy %s is not in the dropped set: %v", p, dropped)
		}
	}
	for i := 1; i < len(doc.Dropped); i++ {
		if doc.Dropped[i].Score > doc.Dropped[i-1].Score {
			t.Fatalf("dropped not in rank order at %d", i)
		}
	}
	return rep
}

// search-duplicate-suppression 3.1: one document in three formats is one
// source file through the API, the copies are dropped, the document keys do
// not change, and a filter selects any copy.
func TestSearchDuplicateFiles(t *testing.T) {
	d := apitest.New(t)
	d.WriteDuplicates()
	d.Configure(nil)
	svc := d.Service()
	d.Index(svc, "")

	doc, _, fail := svc.Search(bg, api.SearchRequest{Question: apitest.DuplicateQuestion})
	if fail != nil {
		t.Fatal(fail)
	}
	checkOneCopyDoc(t, doc)
	if !slices.Contains(hitPaths(doc.Hits), "other.md") {
		t.Fatalf("the other document is not a source: %v", hitPaths(doc.Hits))
	}
	if got := keys(t, doc); got != "dropped filters hits mode notice" {
		t.Fatalf("document keys: %s", got)
	}
	if got := keys(t, doc.Dropped[0]); got != "char_end char_start first_line heading in_keyword in_vector kind last_line locator page path score text" {
		t.Fatalf("dropped keys: %s", got)
	}

	for _, p := range apitest.DuplicateCopies {
		doc, _, fail := svc.Search(bg, api.SearchRequest{Question: `file:"` + p + `" ` + apitest.DuplicateQuestion})
		if fail != nil {
			t.Fatal(fail)
		}
		if got := hitPaths(doc.Hits); len(got) == 0 || len(copyFiles(got)) != 1 || copyFiles(got)[p] == 0 {
			t.Fatalf("filter %s: hits %v", p, got)
		}
		if got := copyFiles(droppedPaths(doc.Dropped)); len(got) > 1 || (len(got) == 1 && got[p] == 0) {
			t.Fatalf("filter %s: dropped %v", p, got)
		}
	}
}

// search-duplicate-suppression 3.1: an answer cites one copy; what was
// retrieved drops the others, with re-ranking off and on.
func TestAskDuplicateFiles(t *testing.T) {
	for _, rerank := range []string{config.RerankOff, config.RerankOn} {
		t.Run(rerank, func(t *testing.T) {
			srv := models(t)
			// The re-ranking call gets the passages in reverse order; any
			// other call gets the default answer.
			srv.Answer = func(messages []llmtest.ChatMessage) []string {
				if len(messages) < 2 || messages[0].Content != llm.RerankPrompt {
					return llmtest.DefaultAnswer(messages)
				}
				var order []string
				for i := strings.Count(messages[1].Content, "<passage number="); i >= 1; i-- {
					order = append(order, strconv.Itoa(i))
				}
				return []string{"[" + strings.Join(order, ",") + "]"}
			}
			d := apitest.New(t)
			d.WriteDuplicates()
			d.Configure(func(c *config.Config) {
				apitest.LocalChat(srv)(c)
				c.Search.Rerank = rerank
			})
			svc := d.Service()
			d.Index(svc, "")

			var retrieved []api.RetrievedDocument
			hooks := &api.AskHooks{Retrieved: func(r api.RetrievedDocument) { retrieved = append(retrieved, r) }}
			res, _, fail := svc.Ask(bg, api.AskRequest{Question: "what did the " + apitest.DuplicateQuestion + " decide?"}, hooks)
			if fail != nil {
				t.Fatal(fail)
			}
			if res.Document.Outcome != api.OutcomeAnswered || len(retrieved) != 1 {
				t.Fatalf("outcome %s, %d retrieved", res.Document.Outcome, len(retrieved))
			}
			if res.Document.Reranked != (rerank == config.RerankOn) || res.Document.RerankNotice != "" {
				t.Fatalf("reranked %v, notice %q", res.Document.Reranked, res.Document.RerankNotice)
			}
			r := retrieved[0]
			rep := ""
			for _, h := range r.Hits {
				if isCopy(h.Path) {
					if rep != "" && rep != h.Path {
						t.Fatalf("the prompt holds %s and %s", rep, h.Path)
					}
					rep = h.Path
				}
			}
			if rep == "" {
				t.Fatalf("no copy is a source: %v", hitPaths(r.Hits))
			}
			dropped := copyFiles(append(droppedPaths(r.Dropped), droppedPaths(r.BudgetDropped)...))
			for _, p := range apitest.DuplicateCopies {
				if p != rep && dropped[p] == 0 {
					t.Fatalf("copy %s is not dropped: %v", p, dropped)
				}
			}
			for _, c := range res.Document.Citations {
				if isCopy(c.Path) && c.Path != rep {
					t.Fatalf("a citation names copy %s", c.Path)
				}
			}
			if got := keys(t, r); got != "budget_dropped dropped filters hits mode notice" {
				t.Fatalf("retrieved keys: %s", got)
			}
		})
	}
}
