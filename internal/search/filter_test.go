package search

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
	"idxr/internal/tokenizer"
	"idxr/internal/vecindex"
)

// withLocal sets time.Local for one test and restores it.
func withLocal(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Skipf("time zone %s: %v", name, err)
	}
	old := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = old })
	return loc
}

// query-filters 1.1: every rule of the syntax.
func TestParse(t *testing.T) {
	withLocal(t, "UTC")
	day := func(s string) time.Time {
		d, err := time.ParseInLocation(dateLayout, s, time.UTC)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	cases := []struct {
		name, in, text string
		want           index.Filter
	}{
		{"no filter", "what is the pricing floor", "what is the pricing floor", index.Filter{}},
		{"folder", "folder:projects/alpha pricing", "pricing", index.Filter{Folders: []string{"projects/alpha"}}},
		{"folder at the end", "pricing folder:projects/alpha", "pricing", index.Filter{Folders: []string{"projects/alpha"}}},
		{"folder in the middle", "the pricing folder:notes floor", "the pricing floor", index.Filter{Folders: []string{"notes"}}},
		{"field name case", "FOLDER:notes Kind:PDF pricing", "pricing", index.Filter{Folders: []string{"notes"}, Kinds: []string{"pdf"}}},
		{"kind md is markdown", "kind:md pricing", "pricing", index.Filter{Kinds: []string{"markdown"}}},
		{"kind markdown", "kind:markdown pricing", "pricing", index.Filter{Kinds: []string{"markdown"}}},
		{"repeated kinds", "kind:md kind:pdf kind:markdown pricing", "pricing", index.Filter{Kinds: []string{"markdown", "pdf"}}},
		{"heading", "heading:Decision pricing", "pricing", index.Filter{Headings: []string{"Decision"}}},
		{"quoted heading", `heading:"Release plan" who signed`, "who signed", index.Filter{Headings: []string{"Release plan"}}},
		{"quoted folder with a space", `folder:"My Notes" pricing`, "pricing", index.Filter{Folders: []string{"My Notes"}}},
		{"quoted value keeps punctuation", `folder:"notes/v1.2" pricing`, "pricing", index.Filter{Folders: []string{"notes/v1.2"}}},
		{"repeated folders", "folder:a folder:b folder:a pricing", "pricing", index.Filter{Folders: []string{"a", "b"}}},
		{"repeated headings", "heading:x heading:y pricing", "pricing", index.Filter{Headings: []string{"x", "y"}}},
		{"trailing slash", "folder:projects/alpha/ pricing", "pricing", index.Filter{Folders: []string{"projects/alpha"}}},
		{"every trailing slash", "folder:projects// pricing", "pricing", index.Filter{Folders: []string{"projects"}}},
		{"after and before", "after:2026-01-01 before:2026-02-01 pricing", "pricing",
			index.Filter{After: day("2026-01-01"), Before: day("2026-02-01")}},
		{"later after and earlier before win, out of order", "after:2026-01-05 after:2026-01-01 before:2026-03-01 before:2026-02-01 pricing", "pricing",
			index.Filter{After: day("2026-01-05"), Before: day("2026-02-01")}},
		{"equal bounds are not inverted", "after:2026-01-01 before:2026-01-01 pricing", "pricing",
			index.Filter{After: day("2026-01-01"), Before: day("2026-01-01")}},
		{"bare value ends at punctuation", "folder:notes, what is pricing?", ", what is pricing?", index.Filter{Folders: []string{"notes"}}},
		{"bare value ends at a period", "pricing in folder:notes.", "pricing in .", index.Filter{Folders: []string{"notes"}}},
		{"punctuation then a quote", `folder:notes,"usage tiers"`, `,"usage tiers"`, index.Filter{Folders: []string{"notes"}}},
		{"several marks at a sentence end", "is it in folder:notes?!", "is it in ?!", index.Filter{Folders: []string{"notes"}}},
		{"bare value ends at a quote", `folder:notes"usage tiers"`, `"usage tiers"`, index.Filter{Folders: []string{"notes"}}},
		{"filter inside a phrase is text", `"folder:notes" pricing`, `"folder:notes" pricing`, index.Filter{}},
		{"phrase then filter", `"usage tiers" kind:md`, `"usage tiers"`, index.Filter{Kinds: []string{"markdown"}}},
		{"unbalanced quote is not a phrase", `pricing " folder:notes`, `pricing "`, index.Filter{Folders: []string{"notes"}}},
		{"unbalanced quote before text", `"pricing folder:notes`, `"pricing`, index.Filter{Folders: []string{"notes"}}},
		{"field not after whitespace", "(folder:notes) pricing", "(folder:notes) pricing", index.Filter{}},
		{"url stays text", "see https://example.com/kind:pdf pricing", "see https://example.com/kind:pdf pricing", index.Filter{}},
		{"url scheme stays text", "https://host pricing", "https://host pricing", index.Filter{}},
		{"unknown field stays text", "tag:alpha author:me pricing", "tag:alpha author:me pricing", index.Filter{}},
		{"prefix of a field name is text", "folders:notes kinds:pdf pricing", "folders:notes kinds:pdf pricing", index.Filter{}},
		{"tab and newline separate", "pricing\tfolder:notes\nfloor", "pricing\tfloor", index.Filter{Folders: []string{"notes"}}},
		{"non-ascii folder", "folder:ñotes/café pricing", "pricing", index.Filter{Folders: []string{"ñotes/café"}}},
		{"after a non-breaking space", "pricing folder:notes", "pricing", index.Filter{Folders: []string{"notes"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			text, f, err := Parse(c.in)
			if err != nil {
				t.Fatalf("Parse(%q): %v", c.in, err)
			}
			if text != c.text {
				t.Errorf("text %q, want %q", text, c.text)
			}
			if !filterEqual(f, c.want) {
				t.Errorf("filter %+v, want %+v", f, c.want)
			}
		})
	}
}

func filterEqual(a, b index.Filter) bool {
	return reflect.DeepEqual(a.Folders, b.Folders) && reflect.DeepEqual(a.Kinds, b.Kinds) &&
		reflect.DeepEqual(a.Headings, b.Headings) && a.After.Equal(b.After) && a.Before.Equal(b.Before)
}

// query-filters 1.2: what is refused, and what the message names.
func TestParseRefuses(t *testing.T) {
	withLocal(t, "UTC")
	cases := []struct {
		in, field string
		says      []string
	}{
		{"kind:doc pricing", "kind", []string{`kind:"doc"`, "markdown, md, or pdf"}},
		{"after:2026-1-1 pricing", "after", []string{`after:"2026-1-1"`, "YYYY-MM-DD"}},
		{"before:01/02/2026 pricing", "before", []string{`before:"01/02/2026"`, "YYYY-MM-DD"}},
		{"after:2026-02-30 pricing", "after", []string{"2026-02-30"}},
		{"after:+2026-01-01 pricing", "after", nil},
		{"after:2026-01-01T00:00 pricing", "after", nil},
		{"folder: pricing", "folder", []string{"empty"}},
		{"folder:, pricing", "folder", []string{"empty"}},
		{`folder:"" pricing`, "folder", []string{"empty"}},
		{`folder:"   " pricing`, "folder", []string{"empty"}},
		{"folder:/ pricing", "folder", []string{"empty"}},
		{"heading:", "heading", []string{"empty"}},
		{`folder:"My Notes pricing`, "folder", []string{"no closing quote"}},
		{"kind:md", "", []string{"no words"}},
		{"folder:notes kind:pdf ?! --", "", []string{"no words"}},
		{`folder:notes ""`, "", nil},
		// Punctuation inside a bare value would cut it short: it is quoted.
		{"folder:projects/v1.2 pricing", "folder", []string{`folder:"projects/v1.2"`, "must be quoted"}},
		{"folder:.obsidian pricing", "folder", []string{`folder:".obsidian"`, "must be quoted"}},
		{"folder:./notes pricing", "folder", []string{"must be quoted"}},
		{"heading:a:b pricing", "heading", []string{"must be quoted"}},
		{"folder:notes,kind:md pricing", "folder", []string{"must be quoted"}},
		{"after:2026-02-01 before:2026-01-01 pricing", "range", []string{"after:2026-02-01 before:2026-01-01"}},
		{"after:2026-01-01 after:2026-03-01 before:2026-02-01 pricing", "range", []string{"after:2026-03-01 before:2026-02-01"}},
		{strings.Repeat("folder:a ", 1) + manyFolders(17) + " pricing", "folder", []string{"at most 16"}},
	}
	for _, c := range cases {
		text, f, err := Parse(c.in)
		var ferr *FilterError
		if !errors.As(err, &ferr) {
			t.Errorf("Parse(%q) = %q, %+v, %v; want a FilterError", c.in, text, f, err)
			continue
		}
		if ferr.Field != c.field {
			t.Errorf("Parse(%q): field %q, want %q", c.in, ferr.Field, c.field)
		}
		for _, s := range c.says {
			if !strings.Contains(err.Error(), s) {
				t.Errorf("Parse(%q): %q does not say %q", c.in, err.Error(), s)
			}
		}
		if text != "" || !f.Empty() {
			t.Errorf("Parse(%q) returned %q, %+v with its error", c.in, text, f)
		}
	}
	// A question of filters alone asks for a question.
	_, _, err := Parse("kind:pdf")
	if !strings.Contains(err.Error(), "Add a question") {
		t.Errorf("filters alone: %v", err)
	}
}

func manyFolders(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString("folder:f")
		b.WriteByte(byte('a' + i))
		b.WriteByte(' ')
	}
	return b.String()
}

// A value in a refusal is escaped and shortened: it cannot carry a control
// sequence to a terminal, and a long one does not flood the message.
func TestFilterErrorEscapesTheValue(t *testing.T) {
	_, _, err := Parse("kind:\x1b[31mred\x07 pricing")
	if err == nil || strings.ContainsAny(err.Error(), "\x1b\x07") {
		t.Fatalf("%q", err)
	}
	_, _, err = Parse(`folder:"` + strings.Repeat("x", 500))
	if err == nil || len(err.Error()) > 300 {
		t.Fatalf("%d bytes: %q", len(err.Error()), err)
	}
}

// The text that is left is what BuildMatch sees, so a filter value never
// reaches the full-text expression.
func TestParseLeavesNoFilterInTheMatch(t *testing.T) {
	text, _, err := Parse(`folder:secret kind:pdf heading:"NEAR x" pricing`)
	if err != nil {
		t.Fatal(err)
	}
	match, ok := BuildMatch(text, tokenizer.English)
	if !ok || match != `"pricing"` {
		t.Fatalf("match %q, %v", match, ok)
	}
}

// query-filters 1.2: a date is the first instant of the local calendar date,
// also when a daylight-saving change skips midnight.
func TestFilterDatesAreLocal(t *testing.T) {
	t.Run("a zone east of UTC", func(t *testing.T) {
		loc := withLocal(t, "Asia/Jakarta")
		_, f, err := Parse("after:2026-01-01 before:2026-02-01 pricing")
		if err != nil {
			t.Fatal(err)
		}
		if want := time.Date(2026, 1, 1, 0, 0, 0, 0, loc); !f.After.Equal(want) {
			t.Errorf("after %v, want %v", f.After, want)
		}
		if want := time.Date(2026, 2, 1, 0, 0, 0, 0, loc); !f.Before.Equal(want) {
			t.Errorf("before %v, want %v", f.Before, want)
		}
		// A file changed at local 00:30 of the first day is in the range;
		// the instant before local midnight is not.
		at := time.Date(2026, 1, 1, 0, 30, 0, 0, loc)
		if at.Before(f.After) || !at.Before(f.Before) {
			t.Errorf("00:30 is outside [%v, %v)", f.After, f.Before)
		}
		if !f.After.Add(-time.Nanosecond).Before(f.After) || f.After.Add(-time.Second).In(loc).Day() != 31 {
			t.Errorf("the second before the bound is not the day before")
		}
		if FilterDate(f.After) != "2026-01-01" || FilterDate(f.Before) != "2026-02-01" || FilterDate(time.Time{}) != "" {
			t.Errorf("dates %q %q", FilterDate(f.After), FilterDate(f.Before))
		}
	})
	t.Run("midnight skipped by daylight saving", func(t *testing.T) {
		// On 2018-11-04 São Paulo moved from 00:00 to 01:00. time.Date
		// gives 23:00 of the day before; the bound is 01:00.
		loc := withLocal(t, "America/Sao_Paulo")
		_, f, err := Parse("after:2018-11-04 pricing")
		if err != nil {
			t.Fatal(err)
		}
		want := time.Date(2018, 11, 4, 1, 0, 0, 0, loc)
		if !f.After.Equal(want) {
			t.Fatalf("after %v, want %v", f.After, want)
		}
		if y, m, d := f.After.Add(-time.Second).In(loc).Date(); y != 2018 || m != 11 || d != 3 {
			t.Fatalf("the second before the bound is %v", f.After.Add(-time.Second).In(loc))
		}
		if FilterDate(f.After) != "2018-11-04" {
			t.Fatalf("date %q", FilterDate(f.After))
		}
	})
	t.Run("a date the zone skipped", func(t *testing.T) {
		// Samoa went from 2011-12-29 to 2011-12-31: after:2011-12-30 starts
		// at the first instant of the 31st, not a day early.
		loc := withLocal(t, "Pacific/Apia")
		_, f, err := Parse("after:2011-12-30 before:2011-12-30 pricing")
		if err != nil {
			t.Fatal(err)
		}
		want := time.Date(2011, 12, 31, 0, 0, 0, 0, loc)
		if !f.After.Equal(want) || !f.Before.Equal(want) {
			t.Fatalf("after %v, before %v, want %v", f.After.In(loc), f.Before.In(loc), want)
		}
		if _, _, d := f.After.Add(-time.Second).In(loc).Date(); d != 29 {
			t.Fatalf("the second before is %v", f.After.Add(-time.Second).In(loc))
		}
	})
	t.Run("midnight repeated by daylight saving", func(t *testing.T) {
		// On 2019-02-17 São Paulo moved from 00:00 back to 23:00 of the 16th,
		// so the 17th begins once, at the second midnight.
		loc := withLocal(t, "America/Sao_Paulo")
		_, f, err := Parse("before:2019-02-17 pricing")
		if err != nil {
			t.Fatal(err)
		}
		if y, m, d := f.Before.In(loc).Date(); y != 2019 || m != 2 || d != 17 {
			t.Fatalf("before %v", f.Before.In(loc))
		}
		if _, _, d := f.Before.Add(-time.Second).In(loc).Date(); d != 16 {
			t.Fatalf("the second before the bound is %v", f.Before.Add(-time.Second).In(loc))
		}
	})
}

// FilterText writes the filter back in the question's syntax, quoting a
// value a bare value could not hold.
func TestFilterText(t *testing.T) {
	withLocal(t, "UTC")
	_, f, err := Parse(`folder:"My Notes" folder:a kind:md heading:"v1.2" after:2026-01-01 before:2026-02-01 x`)
	if err != nil {
		t.Fatal(err)
	}
	want := `folder:"My Notes" folder:a kind:markdown heading:"v1.2" after:2026-01-01 before:2026-02-01`
	if got := FilterText(f); got != want {
		t.Fatalf("%s\nwant %s", got, want)
	}
	// What FilterText writes parses back to the same filter.
	_, again, err := Parse(FilterText(f) + " x")
	if err != nil || !filterEqual(again, f) {
		t.Fatalf("%+v, %v", again, err)
	}
	if FilterText(index.Filter{}) != "" {
		t.Fatal("an empty filter has text")
	}
}

// CleanQuestion takes the filters out of a question that parses and leaves
// one that does not as it is.
func TestCleanQuestion(t *testing.T) {
	for in, want := range map[string]string{
		"folder:notes pricing": "pricing",
		"kind:doc pricing":     "kind:doc pricing",
		"kind:md":              "kind:md",
		"pricing":              "pricing",
		"":                     "",
	} {
		if got := CleanQuestion(in); got != want {
			t.Errorf("CleanQuestion(%q) = %q, want %q", in, got, want)
		}
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{`folder:"My Notes" pricing`, `"folder:x" kind:md y`, `after:2026-01-01 z`, `a"b folder:"c`, "kind:\xff x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, q string) {
		text, filter, err := Parse(q)
		if err != nil {
			var ferr *FilterError
			if !errors.As(err, &ferr) {
				t.Fatalf("not a FilterError: %v", err)
			}
			return
		}
		if len(text) > len(q) {
			t.Fatalf("text grew: %q from %q", text, q)
		}
		if !filter.Empty() {
			// The filter is written back as it parsed.
			_, again, err := Parse(FilterText(filter) + " x")
			if err != nil || !filterEqual(again, filter) {
				t.Fatalf("%q: %+v then %+v, %v", q, filter, again, err)
			}
		}
	})
}

var filterNotes = map[string]string{
	"projects/alpha/pricing.md": "# Alpha\n\n## Pricing\n\nAlpha charges a floor of ten dollars a month for every account.\n",
	"projects/alpha/deploy.md":  "# Alpha deploy\n\n## Rollback\n\nA rollback of alpha is a redeploy of the previous image.\n",
	"projects/beta/pricing.md":  "# Beta\n\n## Pricing\n\nBeta pricing has usage tiers with a floor and a minimum charge.\n",
	"notes/pricing.md":          "# Pricing\n\nThe pricing of the whole company: tiers, a floor, and what each account pays.\n",
	"garden.md":                 "# Garden\n\nTomatoes need six hours of sun and regular watering.\n",
}

func inFolder(r Result, folder string) bool {
	for _, h := range r.Hits {
		if !strings.HasPrefix(h.Path, folder+"/") {
			return false
		}
	}
	return true
}

// query-filters 3.1, 4.1: the filter applies on both paths before ranking,
// and the result carries it.
func TestSearchWithFilters(t *testing.T) {
	ctx := context.Background()
	t.Run("keyword", func(t *testing.T) {
		c := newCorpus(t, filterNotes)
		c.index(t)
		e := &Engine{Store: c.store, Options: DefaultOptions()}
		r, err := e.Search(ctx, "folder:projects/beta pricing")
		if err != nil {
			t.Fatal(err)
		}
		if got := slices.Compact(hitPaths(r)); !reflect.DeepEqual(got, []string{"projects/beta/pricing.md"}) || r.Mode != ModeKeyword {
			t.Fatalf("hits %q, mode %v", got, r.Mode)
		}
		if !reflect.DeepEqual(r.Filters.Folders, []string{"projects/beta"}) {
			t.Fatalf("filters %+v", r.Filters)
		}
		// Unfiltered, the same word finds every pricing note.
		r, err = e.Search(ctx, "pricing")
		if err != nil || len(r.Hits) < 3 || !r.Filters.Empty() {
			t.Fatalf("%q, %+v, %v", hitPaths(r), r.Filters, err)
		}
		// A filter that matches nothing finds nothing, and is not a failure.
		r, err = e.Search(ctx, "folder:nowhere pricing")
		if err != nil || len(r.Hits) != 0 {
			t.Fatalf("%q, %v", hitPaths(r), err)
		}
		// An invalid filter searches nothing.
		var ferr *FilterError
		if _, err := e.Search(ctx, "kind:doc pricing"); !errors.As(err, &ferr) {
			t.Fatalf("%v", err)
		}
		if _, err := e.SearchQuery(ctx, Query{Text: " ?! ", Filter: index.Filter{Kinds: []string{"pdf"}}}); !errors.As(err, &ferr) || ferr.Field != "" {
			t.Fatalf("a filtered query with no word: %v", err)
		}
	})
	t.Run("hybrid", func(t *testing.T) {
		c := newCorpus(t, filterNotes)
		emb := &llmtest.Embedder{}
		c.ix.Embedder = emb
		c.index(t)
		e := &Engine{Store: c.store, Embedder: emb, Options: DefaultOptions()}
		// "what does it cost" shares no word with the alpha note; only the
		// meaning-based path can find it there.
		r, err := e.Search(ctx, "folder:projects/alpha what does it cost")
		if err != nil {
			t.Fatal(err)
		}
		if r.Mode != ModeHybrid || len(r.Hits) == 0 || !inFolder(r, "projects/alpha") {
			t.Fatalf("hits %q, mode %v, notice %q", hitPaths(r), r.Mode, r.Notice)
		}
		if r.Hits[0].Path != "projects/alpha/pricing.md" || !r.Hits[0].InVector {
			t.Fatalf("first hit %+v", r.Hits[0])
		}
		// The filtered path never opens the vector index.
		if e.VectorIndex() != "" {
			t.Fatalf("a filtered question opened the %s index", e.VectorIndex())
		}
		// The unfiltered question still goes through it, and ranks the
		// other folders too.
		r, err = e.Search(ctx, "what does it cost")
		if err != nil || r.Mode != ModeHybrid || inFolder(r, "projects/alpha") {
			t.Fatalf("%q, %v, %v", hitPaths(r), r.Mode, err)
		}
		if e.VectorIndex() == "" {
			t.Fatal("an unfiltered question did not use the vector index")
		}
		// Nothing matches: no hit, no failure, and the path stays on.
		r, err = e.Search(ctx, "folder:nowhere what does it cost")
		if err != nil || len(r.Hits) != 0 || r.Mode != ModeHybrid || r.Notice != "" {
			t.Fatalf("%q, %v, %q, %v", hitPaths(r), r.Mode, r.Notice, err)
		}
	})
	t.Run("large corpus", func(t *testing.T) {
		// A corpus over the exact-scan limit, where an unfiltered question
		// is answered by the approximate index, is still scanned exactly
		// under a filter.
		defer index.SetVectorLimitsForTest(index.VectorLimits{MemoryMax: 1, ExactMax: 2})()
		c := newCorpus(t, filterNotes)
		emb := &llmtest.Embedder{}
		c.ix.Embedder = emb
		c.index(t)
		e := &Engine{Store: c.store, Embedder: emb, Options: DefaultOptions()}
		r, err := e.Search(ctx, "folder:projects/beta kind:md what does it cost")
		if err != nil || r.Mode != ModeHybrid || !inFolder(r, "projects/beta") || len(r.Hits) == 0 {
			t.Fatalf("%q, %v, %v", hitPaths(r), r.Mode, err)
		}
		if e.VectorIndex() != "" {
			t.Fatalf("opened %s", e.VectorIndex())
		}
		if _, err := e.Search(ctx, "what does it cost"); err != nil || e.VectorIndex() != vecindex.IVF {
			t.Fatalf("unfiltered: %v, %v", e.VectorIndex(), err)
		}
	})
}
