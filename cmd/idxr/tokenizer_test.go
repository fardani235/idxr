package main

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/index"
	idxsession "idxr/internal/session"
	"idxr/internal/tokenizer"
)

// These tests cover the keyword tokenizer through the commands
// (language-aware-search 1.2, 3.2, 4.1).

const hargaNote = "# Harga\n\nKami menaikkan harga langganan bulan ini setelah diskusi panjang dengan seluruh tim.\n"

func tokenizerOf(t *testing.T, d *desk) string {
	t.Helper()
	cfg, _, err := config.Load(d.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Search.Tokenizer
}

func recordedTokenizer(t *testing.T, d *desk) string {
	t.Helper()
	s, err := index.Open(d.indexFile())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	v, err := s.Meta(index.MetaSearchTokenizer)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// Task 1.2: the default, the flag, the variable, show, and set.
func TestConfigTokenizer(t *testing.T) {
	d := newDesk(t)
	d.configure(func(c *config.Config) {
		c.Chat.Backend, c.Chat.LocalModel, c.Chat.ContextTokens = config.ChatLocal, "llama3.2", 8192
		c.Search.Mode, c.Search.EmbeddingModel = config.SearchHybrid, "embed-x"
	})
	before, _, _ := config.Load(d.cfgPath)

	// The default is shown, on the search row, next to the mode.
	r := d.run("config")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "search         hybrid, tokenizer english, embeddings local, model embed-x, embedding price not set (0), re-ranking off, relevance floor automatic (0)\n") {
		t.Fatalf("%s", r.stdout)
	}
	// The flag and the variable are shown and write nothing; the flag wins.
	r = d.run("config", "--tokenizer", "trigram")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, ", tokenizer trigram,") || !strings.Contains(r.stdout, "overrides      --tokenizer\n") {
		t.Fatalf("%s", r.stdout)
	}
	d.environ["IDXR_TOKENIZER"] = "unicode"
	r = d.run("config", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if got := doc["config"].(map[string]any)["search"].(map[string]any)["tokenizer"]; got != "unicode" {
		t.Fatalf("from the variable: %v", got)
	}
	r = d.run("config", "--tokenizer", "trigram")
	if !strings.Contains(r.stdout, ", tokenizer trigram,") || !strings.Contains(r.stdout, "overrides      --tokenizer\n") {
		t.Fatalf("flag over variable: %s", r.stdout)
	}
	delete(d.environ, "IDXR_TOKENIZER")
	if got := tokenizerOf(t, d); got != "english" {
		t.Fatalf("showing wrote the file: %q", got)
	}

	// config set writes it and leaves the other settings alone.
	for _, name := range []string{"unicode", "trigram", "english"} {
		r = d.run("config", "set", "--tokenizer", name)
		wantStatus(t, r, exitOK)
		if !strings.HasSuffix(r.stdout, "\nwritten\n") || r.stderr != "" {
			t.Fatalf("%q %q", r.stdout, r.stderr)
		}
		after, _, err := config.Load(d.cfgPath)
		if err != nil || after.Search.Tokenizer != name {
			t.Fatalf("%s: %+v %v", name, after.Search, err)
		}
		want := before
		want.Search.Tokenizer = name
		if !reflect.DeepEqual(after, want) {
			t.Fatalf("%s: another setting changed:\n%+v\n%+v", name, after, want)
		}
		if raw := d.rawConfig(); raw["search"].(map[string]any)["tokenizer"] != name {
			t.Fatalf("the file holds %v", raw["search"])
		}
	}
	// A set of something else keeps the tokenizer.
	wantStatus(t, d.run("config", "set", "--tokenizer", "unicode"), exitOK)
	wantStatus(t, d.run("config", "set", "--chat", "none"), exitOK)
	if got := tokenizerOf(t, d); got != "unicode" {
		t.Fatalf("another set changed the tokenizer: %q", got)
	}
	// The variable is written too, as every setting is.
	d.environ["IDXR_TOKENIZER"] = "trigram"
	wantStatus(t, d.run("config", "set"), exitOK)
	if got := tokenizerOf(t, d); got != "trigram" {
		t.Fatalf("from the variable: %q", got)
	}
}

// Task 1.2: an unknown value is rejected with the setting and its source
// named, nothing is written, and the value is not echoed raw.
func TestConfigRejectsAnUnknownTokenizer(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	saved, _ := os.ReadFile(d.cfgPath)

	for _, c := range []struct {
		env  string
		args []string
		want []string
	}{
		{"", []string{"--tokenizer", "icu"}, []string{"search.tokenizer", `"icu"`, "english, unicode, trigram", "(set by --tokenizer)"}},
		{"", []string{"--tokenizer", "English"}, []string{"search.tokenizer", "(set by --tokenizer)"}},
		{"", []string{"--tokenizer", "porter unicode61', content='"}, []string{"search.tokenizer", "(set by --tokenizer)"}},
		{"ngram", nil, []string{"search.tokenizer", `"ngram"`, "(set by IDXR_TOKENIZER)"}},
		{"", []string{"--tokenizer", "x\x1b]0;owned\x07" + strings.Repeat("y", 4000)}, []string{"search.tokenizer", "(set by --tokenizer)"}},
	} {
		d.environ["IDXR_TOKENIZER"] = c.env
		for _, set := range []bool{false, true} {
			args := []string{"config"}
			if set {
				args = append(args, "set")
			}
			r := d.run(append(args, c.args...)...)
			wantStatus(t, r, exitFailure)
			for _, want := range c.want {
				if !strings.Contains(r.stderr, want) {
					t.Errorf("%v: standard error lacks %q:\n%s", c.args, want, r.stderr)
				}
			}
			if strings.ContainsAny(r.stdout+r.stderr, "\x1b\x07") || len(r.stderr) > 600 {
				t.Errorf("%v: the value was echoed raw or whole (%d bytes)", c.args, len(r.stderr))
			}
			if set && !strings.HasSuffix(r.stdout, "\nnot written\n") {
				t.Errorf("%v: %q", c.args, r.stdout)
			}
		}
	}
	delete(d.environ, "IDXR_TOKENIZER")
	// An empty value is a usage error, as for every flag that needs one.
	if r := d.run("config", "set", "--tokenizer", ""); r.status != exitUsage || !strings.Contains(r.stderr, "--tokenizer is empty") {
		t.Fatalf("status %d: %s", r.status, r.stderr)
	}
	if now, _ := os.ReadFile(d.cfgPath); string(now) != string(saved) {
		t.Fatal("a rejected value changed the file")
	}
	// A file that holds an unknown tokenizer is refused, by every command.
	d.writeConfig(`{"version": 1, "folder": "` + d.notes + `", "search": {"tokenizer": "icu"}}`)
	for _, args := range [][]string{{"config"}, {"index"}, {"ask", "pricing"}} {
		if r := d.run(args...); r.status != exitFailure || !strings.Contains(r.stderr, "search.tokenizer") {
			t.Errorf("%v: status %d: %s", args, r.status, r.stderr)
		}
	}
}

// Task 1.2: the help names the flag, its variable, and the three values.
func TestConfigHelpNamesTheTokenizer(t *testing.T) {
	d := newDesk(t)
	for _, args := range [][]string{{"config", "--help"}, {"config", "set", "--help"}} {
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		if !strings.Contains(r.stderr, "    --tokenizer name            IDXR_TOKENIZER           keyword tokenizer: english, unicode, or trigram\n") {
			t.Errorf("%v:\n%s", args, r.stderr)
		}
	}
	if !strings.Contains(configFlagsHelp, "no file is read again and nothing is embedded again") {
		t.Error("the help does not say what a change costs")
	}
	// Every flag of the table is in the help, with its variable.
	for i, name := range config.EnvNames() {
		if !strings.Contains(configFlagsHelp, "--"+configFlags[i].name+" ") || !strings.Contains(configFlagsHelp, name+" ") {
			t.Errorf("the help lacks --%s or %s", configFlags[i].name, name)
		}
	}
}

// Task 4.1: the document names the tokenizer and the rebuild, the result
// line is on standard error also with --quiet, and the summary sentence is
// the one it always was.
func TestIndexReportsAKeywordRebuild(t *testing.T) {
	d := newDesk(t)
	d.write(d.notes, "harga.md", hargaNote)
	d.configure(nil)
	r := d.run("index")
	wantStatus(t, r, exitOK)
	if strings.Contains(r.stderr, "keyword index") {
		t.Fatalf("a first run with the default tokenizer:\n%s", r.stderr)
	}
	wantStatus(t, d.run("config", "set", "--tokenizer", "trigram"), exitOK)

	// The setting changed, and no run yet: the index answers by its own
	// rules. A substring finds nothing, the English stem still does.
	r = d.run("ask", "--json", "--no-index", "arga")
	if doc, _ := document(t, r.stdout); len(doc["citations"].([]any)) != 0 {
		t.Fatalf("before the run, a substring matched: %s", r.stdout)
	}
	r = d.run("ask", "--json", "--no-index", "decide")
	if !strings.Contains(r.stdout, `"path":"pricing.md"`) {
		t.Fatalf("before the run, the stem did not match: %s", r.stdout)
	}
	if got := recordedTokenizer(t, d); got != "english" {
		t.Fatalf("ask --no-index changed the index: %q", got)
	}

	const line = "idxr: The keyword index was rebuilt for the trigram tokenizer.\n"
	r = d.run("index", "--quiet")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stderr, line) {
		t.Fatalf("--quiet hid the result line:\n%q", r.stderr)
	}
	if strings.Contains(r.stderr, "The index was rebuilt because") {
		t.Fatalf("a keyword rebuild was reported as an index rebuild:\n%s", r.stderr)
	}
	want := "Indexed " + d.notes + ": 3 files with text, 3 passages (0 read, 4 unchanged, 0 removed), 1 problem.\n"
	if _, err := os.Stat("/usr/bin/pdftotext"); err == nil && r.stdout != want {
		t.Fatalf("the summary changed:\n%q\nwant\n%q", r.stdout, want)
	}
	if strings.Count(r.stdout, "\n") != 1 || strings.Contains(r.stdout, "tokenizer") {
		t.Fatalf("the summary is not one sentence: %q", r.stdout)
	}
	if got := recordedTokenizer(t, d); got != "trigram" {
		t.Fatalf("recorded %q", got)
	}
	// The next question uses the trigram rules.
	r = d.run("ask", "--json", "--no-index", "arga")
	if !strings.Contains(r.stdout, `"path":"harga.md"`) {
		t.Fatalf("after the run: %s", r.stdout)
	}
	// And the next run has nothing to rebuild.
	r = d.run("index", "--json", "--quiet")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if doc["tokenizer"] != "trigram" || doc["keyword_rebuilt"] != false || doc["warning"] != "" || strings.Contains(r.stderr, "keyword index") {
		t.Fatalf("%s\n%s", r.stdout, r.stderr)
	}

	// The document carries the rebuild, and the warning.
	wantStatus(t, d.run("config", "set", "--tokenizer", "unicode"), exitOK)
	r = d.run("index", "--json", "--quiet")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	if doc["tokenizer"] != "unicode" || doc["keyword_rebuilt"] != true || doc["rebuilt"] != "" ||
		doc["warning"] != "The keyword index was rebuilt for the unicode tokenizer." ||
		doc["passages"] != 3.0 || doc["removed"] != 0.0 {
		t.Fatalf("%s", r.stdout)
	}
	if !strings.Contains(r.stderr, "idxr: The keyword index was rebuilt for the unicode tokenizer.\n") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
}

// Task 4.1: ask is a run that can rebuild the keyword index, and says so.
func TestAskReportsAKeywordRebuild(t *testing.T) {
	d := newDesk(t)
	d.write(d.notes, "harga.md", hargaNote)
	d.configure(nil)
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	wantStatus(t, d.run("config", "set", "--tokenizer", "trigram"), exitOK)

	r := d.run("ask", "--json", "--quiet", "arga")
	doc, _ := document(t, r.stdout)
	if !strings.Contains(r.stdout, `"path":"harga.md"`) {
		t.Fatalf("the question did not use the rebuilt index: %s", r.stdout)
	}
	const line = "The keyword index was rebuilt for the trigram tokenizer."
	warnings, _ := doc["warnings"].([]any)
	found := false
	for _, w := range warnings {
		found = found || w == line
	}
	if !found || !strings.Contains(r.stderr, "idxr: "+line+"\n") {
		t.Fatalf("warnings %v\nstandard error:\n%s", warnings, r.stderr)
	}
	// The second question has nothing to say about it.
	r = d.run("ask", "--json", "--quiet", "arga")
	if strings.Contains(r.stdout+r.stderr, "keyword index") {
		t.Fatalf("%s\n%s", r.stdout, r.stderr)
	}
	// Two characters cannot match a trigram index: no passage is found.
	r = d.run("ask", "--json", "--quiet", "ga di ok")
	doc, _ = document(t, r.stdout)
	if len(doc["citations"].([]any)) != 0 {
		t.Fatalf("short words matched: %s", r.stdout)
	}
}

// Task 4.1: a run that ends after it starts and before it reads the folder
// still names the tokenizer of the configuration.
func TestIndexDocumentNamesTheTokenizerOfARunThatEndsEarly(t *testing.T) {
	d := newDesk(t)
	d.configure(func(c *config.Config) { c.Search.Tokenizer = "unicode" })
	d.beforeIndex = func(sess *idxsession.Session, _ *index.Indexer) { sess.Store.Close() }
	r := d.run("index", "--json")
	wantStatus(t, r, exitFailure)
	doc, _ := document(t, r.stdout)
	if doc["tokenizer"] != "unicode" || doc["keyword_rebuilt"] != false || doc["error"] == "" {
		t.Fatalf("%s", r.stdout)
	}
	if !strings.Contains(r.stderr, "Indexing stopped") || strings.Contains(r.stderr, "keyword index") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}

	// A run whose index cannot be opened has no summary: the field is empty.
	d = newDesk(t)
	r = d.run("index", "--json") // no configuration
	wantStatus(t, r, exitFailure)
	if doc, _ := document(t, r.stdout); doc["tokenizer"] != "" || doc["keyword_rebuilt"] != false {
		t.Fatalf("%s", r.stdout)
	}
}

// Task 4.1: the rebuild happens before the folder is read, so a run that is
// interrupted or stops after it still says that it happened.
func TestStoppedRunStillReportsTheKeywordRebuild(t *testing.T) {
	const line = "idxr: The keyword index was rebuilt for the trigram tokenizer.\n"

	t.Run("interrupted", func(t *testing.T) {
		d := newDesk(t)
		d.configure(nil)
		wantStatus(t, d.run("index", "--quiet"), exitOK)
		wantStatus(t, d.run("config", "set", "--tokenizer", "trigram"), exitOK)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		// The first progress event comes after the rebuild and before a file
		// is read.
		d.beforeIndex = func(_ *idxsession.Session, ix *index.Indexer) {
			ix.OnProgress = func(index.Progress) { cancel() }
		}
		r := d.runWith(invocation{ctx: ctx, signal: 2}, "index", "--json", "--quiet")
		wantStatus(t, r, 130)
		doc, _ := document(t, r.stdout)
		if doc["cancelled"] != true || doc["tokenizer"] != "trigram" || doc["keyword_rebuilt"] != true {
			t.Fatalf("%s", r.stdout)
		}
		if !strings.Contains(r.stderr, line) {
			t.Fatalf("standard error:\n%s", r.stderr)
		}
		// It was not undone: the index is a trigram one, and complete.
		if got := recordedTokenizer(t, d); got != "trigram" {
			t.Fatalf("recorded %q", got)
		}
		d.beforeIndex = nil
		r = d.run("index", "--json", "--quiet")
		wantStatus(t, r, exitOK)
		if doc, _ := document(t, r.stdout); doc["keyword_rebuilt"] != false || doc["passages"] != 2.0 {
			t.Fatalf("the run after: %s", r.stdout)
		}
	})

	t.Run("stopped", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root reads a folder without permission")
		}
		d := newDesk(t)
		d.configure(nil)
		wantStatus(t, d.run("index", "--quiet"), exitOK)
		wantStatus(t, d.run("config", "set", "--tokenizer", "trigram"), exitOK)
		// The folder cannot be listed once the run has started.
		d.beforeIndex = func(*idxsession.Session, *index.Indexer) {
			if err := os.Chmod(d.notes, 0); err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() { os.Chmod(d.notes, 0o755) })
		r := d.run("index", "--quiet")
		os.Chmod(d.notes, 0o755)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, line) || !strings.Contains(r.stderr, "Indexing stopped") || r.stdout != "" {
			t.Fatalf("stdout %q\nstandard error:\n%s", r.stdout, r.stderr)
		}
	})
}

func TestKeywordWarning(t *testing.T) {
	for _, typ := range tokenizer.All() {
		got := keywordWarning(index.Summary{Tokenizer: typ.String(), KeywordRebuilt: true})
		if got != "The keyword index was rebuilt for the "+typ.String()+" tokenizer." {
			t.Errorf("%s: %q", typ, got)
		}
	}
	for _, sum := range []index.Summary{
		{},
		{Tokenizer: "trigram"},
		{KeywordRebuilt: true},
		// Only one of the three names is ever printed.
		{Tokenizer: "x\x1b[2J", KeywordRebuilt: true},
		{Tokenizer: "Trigram", KeywordRebuilt: true},
	} {
		if got := keywordWarning(sum); got != "" {
			t.Errorf("%+v: %q", sum, got)
		}
	}
}
