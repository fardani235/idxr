package api_test

import (
	"os"
	"strings"
	"testing"

	"idxr/internal/api"
	"idxr/internal/api/apitest"
	"idxr/internal/config"
	"idxr/internal/conversation"
)

const sessionKeys = "created exchanges folder id orphaned title updated workspace"

const exchangeKeys = "answer answer_tokens at body citations context_tokens exchange model note number origin partial " +
	"prompt_tokens question sources_dropped sources_used"

// local-api-mcp 2.3, 4.1: the stored conversations are listed, shown,
// exported, and deleted; a machine with no store has none, and reading
// creates none.
func TestSessions(t *testing.T) {
	srv := models(t)
	d := apitest.New(t)
	_, addWork := d.AddWorkspace("work", "# Budget\n\nThe quarterly budget review is on the first Monday of the month.\n")
	d.Configure(func(c *config.Config) { apitest.LocalChat(srv)(c); addWork(c) })
	svc := d.Service()
	d.Index(svc, "")
	d.Index(svc, "work")

	// No store: an empty list and not found, and nothing is created.
	const noID = "20260101T000000-abcdef"
	unchanged(t, "session reads with no store", func() {
		list, name, fail := svc.Sessions(api.SessionsRequest{})
		if fail != nil || name != "default" || text(t, list) != `{"sessions":[]}` {
			t.Fatalf("list: %s %v", text(t, list), fail)
		}
		if list, _, fail := svc.Sessions(api.SessionsRequest{All: true}); fail != nil || len(list.Sessions) != 0 {
			t.Fatalf("all: %+v %v", list, fail)
		}
		_, fail = svc.Session(noID)
		wantCode(t, "show", fail, api.CodeNotFound)
		_, fail = svc.SessionMarkdown(noID)
		wantCode(t, "markdown", fail, api.CodeNotFound)
		_, fail = svc.DeleteSession(noID)
		wantCode(t, "delete", fail, api.CodeNotFound)
		marks, _, fail := svc.Bookmarks(api.WorkspaceRequest{})
		if fail != nil || text(t, marks) != `{"bookmarks":[]}` {
			t.Fatalf("bookmarks: %s %v", text(t, marks), fail)
		}
		_, fail = svc.ToggleBookmark(api.BookmarkRequest{Session: noID, Exchange: 1})
		wantCode(t, "toggle", fail, api.CodeNotFound)
		wantCode(t, "delete bookmark", svc.DeleteBookmark(api.BookmarkRequest{Session: noID, Exchange: 1}), api.CodeNotFound)
	}, d.Base)
	if _, err := os.Stat(d.State); !os.IsNotExist(err) {
		t.Fatalf("a read created the state directory: %v", err)
	}

	ask := func(workspace, q, session string) string {
		t.Helper()
		res, _, fail := svc.Ask(bg, api.AskRequest{Workspace: workspace, Question: q, Session: session}, nil)
		if fail != nil || !res.Document.SessionSaved {
			t.Fatalf("ask %q: %+v %v", q, res, fail)
		}
		return res.Document.Session
	}
	notes := ask("", "what is the pricing floor?", api.NewSession)
	ask("", "and when is it paid?", notes)
	work := ask("work", "when is the budget review?", api.NewSession)

	// The list of a workspace, and of all.
	list, _, fail := svc.Sessions(api.SessionsRequest{})
	if fail != nil || len(list.Sessions) != 1 || list.Sessions[0].ID != notes || list.Sessions[0].Exchanges != 2 ||
		list.Sessions[0].Workspace != "default" || list.Sessions[0].Folder != d.Notes || list.Sessions[0].Orphaned ||
		list.Sessions[0].Title != "what is the pricing floor?" {
		t.Fatalf("list: %s %v", text(t, list), fail)
	}
	if got := keys(t, list.Sessions[0]); got != sessionKeys {
		t.Fatalf("session keys: %s", got)
	}
	for _, at := range []string{list.Sessions[0].Created, list.Sessions[0].Updated} {
		if !strings.HasSuffix(at, "Z") || len(at) != len("2026-01-02T03:04:05Z") {
			t.Fatalf("a session time is not UTC RFC 3339: %q", at)
		}
	}
	if list, name, fail := svc.Sessions(api.SessionsRequest{Workspace: "work"}); fail != nil || name != "work" || len(list.Sessions) != 1 || list.Sessions[0].ID != work {
		t.Fatalf("list of another workspace: %+v %v", list, fail)
	}
	all, _, fail := svc.Sessions(api.SessionsRequest{All: true})
	if fail != nil || len(all.Sessions) != 2 {
		t.Fatalf("all: %+v %v", all, fail)
	}
	_, _, fail = svc.Sessions(api.SessionsRequest{All: true, Workspace: "work"})
	wantCode(t, "all with a workspace", fail, api.CodeBadRequest)
	_, _, fail = svc.Sessions(api.SessionsRequest{Workspace: "nowhere"})
	wantCode(t, "an unknown workspace", fail, api.CodeNotFound)

	// One conversation, with its exchanges, their sequence numbers, and
	// their citations. The id finds it whatever the workspace.
	show, fail := svc.Session(work)
	if fail != nil || show.Session.ID != work || show.Session.Workspace != "work" || len(show.Exchanges) != 1 {
		t.Fatalf("show: %s %v", text(t, show), fail)
	}
	show, fail = svc.Session(notes)
	if fail != nil || len(show.Exchanges) != 2 || keys(t, show) != "exchanges session" || keys(t, show.Exchanges[0]) != exchangeKeys {
		t.Fatalf("show: %s %v", text(t, show), fail)
	}
	for i, ex := range show.Exchanges {
		if ex.Number != i+1 || ex.Exchange != i+1 || ex.Body != "prose" || ex.Answer == "" || ex.Model != "qwen-test" || ex.Origin != "local" ||
			!strings.HasSuffix(ex.At, "Z") || len(ex.Citations) == 0 {
			t.Fatalf("exchange %d: %s", i, text(t, ex))
		}
		c := ex.Citations[0]
		if keys(t, c) != "first_line heading kind last_line locator number page path" || c.Path != "pricing.md" || c.Kind != "markdown" || c.Locator == "" {
			t.Fatalf("citation: %s", text(t, c))
		}
	}
	// No passage text is stored, so none is returned.
	if strings.Contains(text(t, show), "twenty dollars a month") {
		t.Fatal("a stored session carries passage text")
	}

	// Markdown is returned, and no file is written.
	var md string
	unchanged(t, "a Markdown export", func() {
		md, fail = svc.SessionMarkdown(notes)
	}, d.Base)
	if fail != nil || !strings.Contains(md, "what is the pricing floor?") || !strings.Contains(md, "pricing.md") {
		t.Fatalf("markdown: %q %v", md, fail)
	}

	// A session whose folder no workspace names any more is orphaned, and is
	// still found by its id and in the list of all.
	d.Configure(apitest.LocalChat(srv))
	all, _, fail = svc.Sessions(api.SessionsRequest{All: true})
	orphaned := 0
	for _, s := range all.Sessions {
		if s.Orphaned {
			orphaned++
			if s.ID != work {
				t.Fatalf("the wrong session is orphaned: %+v", s)
			}
		}
	}
	if fail != nil || len(all.Sessions) != 2 || orphaned != 1 {
		t.Fatalf("all after a workspace was removed: %s %v", text(t, all), fail)
	}
	if show, fail := svc.Session(work); fail != nil || !show.Session.Orphaned {
		t.Fatalf("an orphaned session: %+v %v", show, fail)
	}

	// Delete removes the conversation and nothing else.
	notesBefore := apitest.Tree(t, d.Notes)
	deleted, fail := svc.DeleteSession(work)
	if fail != nil || deleted.Session != work || !deleted.Deleted {
		t.Fatalf("delete: %+v %v", deleted, fail)
	}
	_, fail = svc.Session(work)
	wantCode(t, "a deleted session", fail, api.CodeNotFound)
	_, fail = svc.DeleteSession(work)
	wantCode(t, "deleting twice", fail, api.CodeNotFound)
	if show, fail := svc.Session(notes); fail != nil || len(show.Exchanges) != 2 {
		t.Fatalf("the other session after a delete: %+v %v", show, fail)
	}
	if after := apitest.Tree(t, d.Notes); text(t, after) != text(t, notesBefore) {
		t.Fatal("deleting a session changed the folder")
	}
	for _, id := range []string{"", "x", "../sessions.db", strings.Repeat("9", 500), "20260101T000000-ABCDEF", notes + "\n"} {
		_, fail = svc.Session(id)
		wantCode(t, "an id that is not one", fail, api.CodeNotFound)
		if strings.ContainsAny(fail.Message, "\n\x1b") || len(fail.Message) > 200 {
			t.Fatalf("message: %q", fail.Message)
		}
		_, fail = svc.DeleteSession(id)
		wantCode(t, "deleting an id that is not one", fail, api.CodeNotFound)
	}
}

// local-api-mcp 4.1: a bookmark is toggled and deleted by the sequence
// number of its exchange, and listed with its source.
func TestBookmarks(t *testing.T) {
	srv := models(t)
	d, svc := indexed(t, apitest.LocalChat(srv))
	res, _, fail := svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?", Session: api.NewSession}, nil)
	if fail != nil || !res.Document.SessionSaved {
		t.Fatalf("%+v %v", res, fail)
	}
	id := res.Document.Session

	// The answer: citation 0.
	added, fail := svc.ToggleBookmark(api.BookmarkRequest{Session: id, Exchange: 1})
	if fail != nil || !added.Added || added.Removed || added.Bookmark == nil {
		t.Fatalf("toggle on: %+v %v", added, fail)
	}
	b := *added.Bookmark
	if b.Session != id || b.Exchange != 1 || b.Citation != 0 || b.Question != "what is the pricing floor?" || b.Answer == "" ||
		b.Body != "prose" || b.Source != nil || !strings.HasSuffix(b.At, "Z") {
		t.Fatalf("the bookmark: %s", text(t, b))
	}
	if got := keys(t, b); got != "answer at body citation exchange question session" {
		t.Fatalf("answer bookmark keys: %s", got)
	}
	// A cited source: its citation number, and the source with it.
	cited, fail := svc.ToggleBookmark(api.BookmarkRequest{Session: id, Exchange: 1, Citation: 1})
	if fail != nil || !cited.Added || cited.Bookmark.Source == nil || cited.Bookmark.Source.Path != "pricing.md" ||
		cited.Bookmark.Source.Number != 1 || cited.Bookmark.Source.Kind != "markdown" {
		t.Fatalf("toggle a citation on: %s %v", text(t, cited), fail)
	}
	if got := keys(t, *cited.Bookmark.Source); got != "first_line heading kind last_line locator number page path" {
		t.Fatalf("source keys: %s", got)
	}

	list, name, fail := svc.Bookmarks(api.WorkspaceRequest{})
	if fail != nil || name != "default" || len(list.Bookmarks) != 2 {
		t.Fatalf("list: %s %v", text(t, list), fail)
	}
	bySource := map[bool]api.BookmarkDocument{}
	for _, m := range list.Bookmarks {
		bySource[m.Source != nil] = m
	}
	if m := bySource[true]; m.Citation != 1 || m.Exchange != 1 || m.Source.Path != "pricing.md" || m.Question == "" {
		t.Fatalf("the listed citation bookmark: %s", text(t, m))
	}
	if m := bySource[false]; m.Citation != 0 || m.Exchange != 1 || m.Answer == "" {
		t.Fatalf("the listed answer bookmark: %s", text(t, m))
	}

	// The second toggle removes it.
	removed, fail := svc.ToggleBookmark(api.BookmarkRequest{Session: id, Exchange: 1})
	if fail != nil || removed.Added || !removed.Removed || removed.Bookmark != nil {
		t.Fatalf("toggle off: %+v %v", removed, fail)
	}
	if text(t, removed) != `{"added":false,"removed":true}` {
		t.Fatalf("removed document: %s", text(t, removed))
	}
	// Delete removes the other, once.
	if fail := svc.DeleteBookmark(api.BookmarkRequest{Session: id, Exchange: 1, Citation: 1}); fail != nil {
		t.Fatalf("delete: %v", fail)
	}
	wantCode(t, "deleting twice", svc.DeleteBookmark(api.BookmarkRequest{Session: id, Exchange: 1, Citation: 1}), api.CodeNotFound)
	if list, _, _ := svc.Bookmarks(api.WorkspaceRequest{}); len(list.Bookmarks) != 0 {
		t.Fatalf("bookmarks left: %s", text(t, list))
	}
	// The exchange was not changed by any of it.
	if show, fail := svc.Session(id); fail != nil || len(show.Exchanges) != 1 || show.Exchanges[0].Answer == "" {
		t.Fatalf("the exchange: %+v %v", show, fail)
	}

	bad := []struct {
		name string
		req  api.BookmarkRequest
		code string
	}{
		{"no session", api.BookmarkRequest{Exchange: 1}, api.CodeBadRequest},
		{"no exchange", api.BookmarkRequest{Session: id}, api.CodeBadRequest},
		{"a negative exchange", api.BookmarkRequest{Session: id, Exchange: -1}, api.CodeBadRequest},
		{"a negative citation", api.BookmarkRequest{Session: id, Exchange: 1, Citation: -1}, api.CodeBadRequest},
		{"a citation out of range", api.BookmarkRequest{Session: id, Exchange: 1, Citation: 1 << 20}, api.CodeBadRequest},
		{"an exchange that is not there", api.BookmarkRequest{Session: id, Exchange: 9}, api.CodeNotFound},
		{"a citation that is not there", api.BookmarkRequest{Session: id, Exchange: 1, Citation: 9}, api.CodeNotFound},
		{"a session that is not there", api.BookmarkRequest{Session: "20260101T000000-abcdef", Exchange: 1}, api.CodeNotFound},
		{"an id that is not one", api.BookmarkRequest{Session: "x' OR 1=1 --", Exchange: 1}, api.CodeNotFound},
	}
	for _, c := range bad {
		_, fail := svc.ToggleBookmark(c.req)
		wantCode(t, "toggle: "+c.name, fail, c.code)
		wantCode(t, "delete: "+c.name, svc.DeleteBookmark(c.req), c.code)
	}

	// The sequence number is persistent: it does not move when an exchange
	// is added, so a bookmark keeps pointing at its exchange.
	if _, _, fail := svc.Ask(bg, api.AskRequest{Question: "and when is it paid?", Session: id}, nil); fail != nil {
		t.Fatal(fail)
	}
	second, fail := svc.ToggleBookmark(api.BookmarkRequest{Session: id, Exchange: 2})
	if fail != nil || !second.Added || second.Bookmark.Question != "and when is it paid?" {
		t.Fatalf("a bookmark on the second exchange: %s %v", text(t, second), fail)
	}
	// Deleting the session removes its bookmarks with it.
	if _, fail := svc.DeleteSession(id); fail != nil {
		t.Fatal(fail)
	}
	if list, _, _ := svc.Bookmarks(api.WorkspaceRequest{}); len(list.Bookmarks) != 0 {
		t.Fatalf("bookmarks of a deleted session: %s", text(t, list))
	}
	// Nothing of this was written inside the folder.
	for path := range apitest.Tree(t, d.Notes) {
		if path != "." && path != "pricing.md" && path != "garden.md" {
			t.Fatalf("%s was written inside the folder", path)
		}
	}
}

// local-api-mcp 1.4: the session store is not opened while the state
// directory lies inside an indexed folder.
func TestStoreIsNotOpenedInsideAFolder(t *testing.T) {
	srv := models(t)
	d := apitest.New(t)
	d.State = d.Notes + "/.state"
	d.Configure(apitest.LocalChat(srv))
	svc := d.Service()
	if problem := svc.StateDirProblem(); !strings.Contains(problem, "inside the folder "+d.Notes) || !strings.Contains(problem, "default") {
		t.Fatalf("problem: %q", problem)
	}
	if root, name, inside := svc.InsideWorkspace(d.Notes + "/sub/api.token"); !inside || root != d.Notes || name != "default" {
		t.Fatalf("inside: %q %q %v", root, name, inside)
	}
	if _, _, inside := svc.InsideWorkspace(d.Base + "/elsewhere/api.token"); inside {
		t.Fatal("a path outside every folder is reported as inside one")
	}
	// A link into the folder is inside it.
	if err := os.Symlink(d.Notes, d.Base+"/link"); err == nil {
		if _, _, inside := svc.InsideWorkspace(d.Base + "/link/api.token"); !inside {
			t.Fatal("a link into the folder is not reported as inside it")
		}
	}
	_, _, fail := svc.Sessions(api.SessionsRequest{})
	wantCode(t, "a session read", fail, api.CodeConflict)
	_, fail = svc.ToggleBookmark(api.BookmarkRequest{Session: "20260101T000000-abcdef", Exchange: 1})
	wantCode(t, "a bookmark", fail, api.CodeConflict)
	if _, err := os.Stat(d.State); !os.IsNotExist(err) {
		t.Fatalf("the state directory was created inside the folder: %v", err)
	}
	if _, err := os.Stat(conversation.Path(d.State)); !os.IsNotExist(err) {
		t.Fatalf("the store was created inside the folder: %v", err)
	}
}
