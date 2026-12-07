package doctor

import (
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
)

// setIndexMeta writes or removes a metadata value of the index on disk, and
// folds the write-ahead log back so the doctor reads the file.
func (b *bench) setIndexMeta(key string, value *string) {
	b.t.Helper()
	s, err := index.Open(b.indexFile())
	if err != nil {
		b.t.Fatal(err)
	}
	if value == nil {
		err = s.DeleteMetaForTest(key)
	} else {
		err = s.SetMeta(key, *value)
	}
	if err != nil {
		b.t.Fatal(err)
	}
	if err := s.CheckpointForTest(); err != nil {
		b.t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		b.t.Fatal(err)
	}
}

// language-aware-search, task 4.2: the index check names the tokenizer the
// index records, next to the counts, and contacts no model for it.
func TestIndexCheckNamesTheTokenizer(t *testing.T) {
	for _, name := range []string{"english", "unicode", "trigram"} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			srv := llmtest.NewServer()
			defer srv.Close()
			b.build(b.configure(func(c *config.Config) {
				c.Search.Tokenizer = name
				c.Local.URL = srv.URL
			}))
			requests := len(srv.Requests())
			before := tree(t, b.base)
			r := b.run()
			want(t, r, CheckIndex, OK, b.indexFile()+", 2 files, 2 passages, "+name+" tokenizer", "")
			if after := tree(t, b.base); after != before {
				t.Fatalf("doctor changed the disk:\n%s\n---\n%s", before, after)
			}
			if n := len(srv.Requests()); n != requests {
				t.Fatalf("%d requests for a keyword configuration", n-requests)
			}
		})
	}

	// The line names what the index records, not what the configuration
	// asks for: the setting changed and no run has rebuilt yet.
	b := newBench(t)
	cfg := b.configure(nil)
	b.build(cfg)
	b.configure(func(c *config.Config) { c.Search.Tokenizer = "trigram" })
	want(t, b.run(), CheckIndex, OK, "2 files, 2 passages, english tokenizer", "")
}

// Task 4.2: an index that records no tokenizer is an English one.
func TestIndexCheckWithoutARecordedTokenizer(t *testing.T) {
	b := newBench(t)
	b.build(b.configure(nil))
	b.setIndexMeta(index.MetaSearchTokenizer, nil)
	r := b.run()
	want(t, r, CheckIndex, OK, "2 files, 2 passages, english tokenizer", "")
	if !r.OK() {
		t.Fatalf("%+v", r.Checks)
	}
}

// Task 4.2: a recorded value that is not a tokenizer fails the check with
// the reason a question fails with, names the command that repairs it, and
// does not carry the value raw.
func TestIndexCheckWithAnUnknownRecordedTokenizer(t *testing.T) {
	b := newBench(t)
	b.build(b.configure(nil))
	for _, bad := range []string{"klingon", "", "Trigram", "x\x1b]0;owned\x07\n" + strings.Repeat("z", 5000)} {
		b.setIndexMeta(index.MetaSearchTokenizer, &bad)
		before := tree(t, b.base)
		r := b.run()
		c := want(t, r, CheckIndex, Fail, "records a keyword tokenizer this build does not know", "idxr index")
		if r.OK() {
			t.Fatalf("%q: the report is ok", bad)
		}
		if !strings.Contains(c.Detail, "english, unicode, trigram") || !strings.Contains(c.Detail, "questions fail until the keyword index is rebuilt") {
			t.Fatalf("%q: detail %q", bad, c.Detail)
		}
		if strings.ContainsAny(c.Detail, "\x1b\x07\n") || len(c.Detail) > len(b.indexFile())+400 {
			t.Fatalf("%q: the detail carries the value raw or whole: %q", bad, c.Detail)
		}
		if after := tree(t, b.base); after != before {
			t.Fatal("doctor changed the disk")
		}
	}
	// The run the hint names repairs it.
	b.build(b.configure(nil))
	want(t, b.run(), CheckIndex, OK, "english tokenizer", "")
}

// A damaged or partly restored file can lose the full-text table. The index
// check fails, names the command that rebuilds it, and the command repairs it.
func TestIndexCheckWithAMissingKeywordTable(t *testing.T) {
	b := newBench(t)
	b.build(b.configure(nil))

	s, err := index.Open(b.indexFile())
	if err != nil {
		b.t.Fatal(err)
	}
	if err := s.DropKeywordTableForTest(); err != nil {
		b.t.Fatal(err)
	}
	if err := s.CheckpointForTest(); err != nil {
		b.t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		b.t.Fatal(err)
	}

	before := tree(t, b.base)
	r := b.run()
	c := want(t, r, CheckIndex, Fail, "has no keyword index", "idxr index")
	if r.OK() {
		t.Fatalf("%+v", r.Checks)
	}
	if !strings.Contains(c.Detail, "questions fail until it is rebuilt") {
		t.Fatalf("detail %q", c.Detail)
	}
	if after := tree(t, b.base); after != before {
		t.Fatal("doctor changed the disk")
	}

	b.build(b.configure(nil))
	want(t, b.run(), CheckIndex, OK, "english tokenizer", "")
}
