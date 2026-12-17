package config

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func str(s string) *string { return &s }

// base is a normalized configuration with two workspaces; "file" is active,
// so the folder of a run is /file.
func base() Config {
	c := Default()
	c.Workspaces = []Workspace{{Name: "file", Folder: "/file"}, {Name: "work", Folder: "/work"}}
	c.Active = "file"
	c.Folder = "/file"
	return c
}

// Task 2.1: each variable and each flag sets its own field.
func TestApplyEveryVariableAndFlag(t *testing.T) {
	values := map[string]string{
		"IDXR_WORKSPACE": "work", "IDXR_FOLDER": "/env", "IDXR_CHAT": "remote", "IDXR_LOCAL_MODEL": "llama3.2", "IDXR_REMOTE_MODEL": "gpt-x",
		"IDXR_LOCAL_URL": "http://127.0.0.1:9", "IDXR_REMOTE_URL": "https://api.example.com/v1",
		"IDXR_SEARCH": "hybrid", "IDXR_EMBED_BACKEND": "remote", "IDXR_EMBED_MODEL": "embed-local",
		"IDXR_REMOTE_EMBED_MODEL": "embed-remote", "IDXR_CONTEXT_TOKENS": "32768",
		"IDXR_MAIL_ADDRESS": "a@example.com", "IDXR_MAIL_FOLDER": "/mail",
		"IDXR_TOKENIZER": "trigram", "IDXR_EMBED_PRICE": "0.02", "IDXR_RERANK": "on",
		"IDXR_MIN_COSINE":       "0.35",
		"IDXR_GOOGLE_CLIENT_ID": "1-x.apps.googleusercontent.com", "IDXR_GOOGLE_ACCOUNT": "g@example.com",
		"IDXR_DB_HOST": "DB.example.com", "IDXR_DB_PORT": "6543", "IDXR_DB_DATABASE": "App", "IDXR_DB_USER": "reader",
		"IDXR_DB_SSLMODE": "verify-full", "IDXR_DB_FOLDER": "/schema",
		"IDXR_OCR_LANGUAGE": "ind+eng",
	}
	if len(values) != len(EnvNames()) {
		t.Fatalf("the test covers %d of %d variables", len(values), len(EnvNames()))
	}
	want := base()
	want.Selected = "work"
	want.Folder = "/env" // a folder for the run wins over the workspace
	want.Chat = Chat{Backend: "remote", LocalModel: "llama3.2", RemoteModel: "gpt-x", ContextTokens: 32768}
	want.Local.URL, want.Remote.URL = "http://127.0.0.1:9", "https://api.example.com/v1"
	want.Search = Search{Mode: "hybrid", EmbeddingBackend: "remote", EmbeddingModel: "embed-local", RemoteEmbeddingModel: "embed-remote",
		Tokenizer: "trigram", EmbeddingPricePerMillion: 0.02, Rerank: "on", MinCosine: 0.35}
	want.Mail = Mail{Address: "a@example.com", Folder: "/mail"}
	want.Google = Google{ClientID: "1-x.apps.googleusercontent.com", Account: "g@example.com"}
	want.DB = DB{Host: "DB.example.com", Port: 6543, Database: "App", User: "reader", SSLMode: "verify-full", Folder: "/schema"}
	want.OCR = &OCR{Language: "ind+eng"}

	got, err := Apply(base(), env(values), Overrides{})
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("from the environment: %v\n%+v\n%+v", err, got, want)
	}
	if s := Sources(env(values), Overrides{}); !reflect.DeepEqual(s, EnvNames()) {
		t.Fatalf("sources %v", s)
	}

	o := Overrides{
		Workspace: str("work"), Folder: str("/env"), Chat: str("remote"), LocalModel: str("llama3.2"), RemoteModel: str("gpt-x"),
		LocalURL: str("http://127.0.0.1:9"), RemoteURL: str("https://api.example.com/v1"),
		Search: str("hybrid"), EmbeddingBackend: str("remote"), EmbeddingModel: str("embed-local"),
		RemoteEmbeddingModel: str("embed-remote"), ContextTokens: str("32768"),
		MailAddress: str("a@example.com"), MailFolder: str("/mail"),
		Tokenizer: str("trigram"), EmbeddingPrice: str("0.02"), Rerank: str("on"),
		MinCosine:      str("0.35"),
		GoogleClientID: str("1-x.apps.googleusercontent.com"), GoogleAccount: str("g@example.com"),
		DBHost: str("DB.example.com"), DBPort: str("6543"), DBDatabase: str("App"), DBUser: str("reader"),
		DBSSLMode: str("verify-full"), DBFolder: str("/schema"),
		OCRLanguage: str("ind+eng"),
	}
	got, err = Apply(base(), nil, o)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("from the flags: %v\n%+v\n%+v", err, got, want)
	}
	if s := Sources(nil, o); len(s) != len(EnvNames()) || s[0] != "--workspace" {
		t.Fatalf("sources %v", s)
	}
}

func TestApplyPrecedence(t *testing.T) {
	// Nothing set: the file.
	got, err := Apply(base(), env(nil), Overrides{})
	if err != nil || !reflect.DeepEqual(got, base()) {
		t.Fatalf("%v %+v", err, got)
	}
	if got, _ := Apply(base(), nil, Overrides{}); !reflect.DeepEqual(got, base()) {
		t.Fatalf("no environment: %+v", got)
	}
	// The environment over the file.
	e := env(map[string]string{"IDXR_FOLDER": "/env", "IDXR_CHAT": "local"})
	got, _ = Apply(base(), e, Overrides{})
	if got.Folder != "/env" || got.Chat.Backend != "local" {
		t.Fatalf("%+v", got)
	}
	// A flag over the environment, and only for the setting it names.
	got, _ = Apply(base(), e, Overrides{Folder: str("/flag")})
	if got.Folder != "/flag" || got.Chat.Backend != "local" {
		t.Fatalf("%+v", got)
	}
	if s := Sources(e, Overrides{Folder: str("/flag")}); !reflect.DeepEqual(s, []string{"IDXR_CHAT", "--folder"}) {
		t.Fatalf("sources %v", s)
	}
	// An empty variable, or one of white space, is unset.
	got, _ = Apply(base(), env(map[string]string{"IDXR_FOLDER": "", "IDXR_CHAT": "  \t"}), Overrides{})
	if !reflect.DeepEqual(got, base()) {
		t.Fatalf("%+v", got)
	}
	// An empty flag is a value: it clears a model.
	with := base()
	with.Chat.RemoteModel = "gpt-x"
	got, _ = Apply(with, env(map[string]string{"IDXR_REMOTE_MODEL": "gpt-y"}), Overrides{RemoteModel: str("")})
	if got.Chat.RemoteModel != "" {
		t.Fatalf("%+v", got.Chat)
	}
	// Values are trimmed.
	got, _ = Apply(base(), env(map[string]string{"IDXR_CHAT": " local\n"}), Overrides{Search: str(" keyword ")})
	if got.Chat.Backend != "local" || got.Search.Mode != "keyword" {
		t.Fatalf("%+v", got)
	}
}

func TestApplyRejectsABadValueAndNamesItsSource(t *testing.T) {
	cases := []struct {
		env  map[string]string
		o    Overrides
		want []string
	}{
		{map[string]string{"IDXR_CHAT": "telepathy"}, Overrides{}, []string{"chat.backend", "IDXR_CHAT"}},
		{nil, Overrides{Chat: str("Remote")}, []string{"chat.backend", "--chat"}},
		{map[string]string{"IDXR_CHAT": "telepathy"}, Overrides{Chat: str("psychic")}, []string{"psychic", "--chat"}},
		{map[string]string{"IDXR_SEARCH": "fuzzy"}, Overrides{}, []string{"search.mode", "IDXR_SEARCH"}},
		{nil, Overrides{EmbeddingBackend: str("cloud")}, []string{"search.embedding_backend", "--embed-backend"}},
		// The local service is on this machine, whatever names it.
		{map[string]string{"IDXR_LOCAL_URL": "http://203.0.113.9:11434"}, Overrides{}, []string{"local.url", "not on this machine", "IDXR_LOCAL_URL"}},
		{nil, Overrides{LocalURL: str("file:///etc/passwd")}, []string{"local.url", "--local-url"}},
		// A remote endpoint in use is https, and holds no credentials.
		{map[string]string{"IDXR_CHAT": "remote", "IDXR_REMOTE_URL": "http://api.example.com/v1"}, Overrides{}, []string{"remote.url", "https", "IDXR_REMOTE_URL"}},
		{nil, Overrides{Chat: str("remote"), RemoteURL: str("https://user:pass@api.example.com")}, []string{"remote.url", "--remote-url"}},
		{map[string]string{"IDXR_LOCAL_MODEL": "x; rm -rf ~"}, Overrides{}, []string{"chat.local_model", "IDXR_LOCAL_MODEL"}},
		{nil, Overrides{RemoteModel: str("gpt\x1b[2J")}, []string{"chat.remote_model", "control character", "--remote-model"}},
		{nil, Overrides{EmbeddingModel: str("$(id)")}, []string{"search.embedding_model", "--embed-model"}},
		{nil, Overrides{RemoteEmbeddingModel: str(strings.Repeat("m", 300))}, []string{"search.remote_embedding_model", "--remote-embed-model"}},
		// Token budgeting, task 2.2: the context window is a whole number
		// from 0 up, and a value that is not one names the setting and where
		// it was set.
		{map[string]string{"IDXR_CONTEXT_TOKENS": "-1"}, Overrides{}, []string{"chat.context_tokens", "-1", "IDXR_CONTEXT_TOKENS"}},
		{nil, Overrides{ContextTokens: str("-4096")}, []string{"chat.context_tokens", "--context-tokens"}},
		{nil, Overrides{ContextTokens: str("1000001")}, []string{"chat.context_tokens", "1000000", "--context-tokens"}},
		{map[string]string{"IDXR_CONTEXT_TOKENS": "lots"}, Overrides{}, []string{"chat.context_tokens", "whole number", "IDXR_CONTEXT_TOKENS"}},
		{nil, Overrides{ContextTokens: str("8k")}, []string{"chat.context_tokens", "--context-tokens"}},
		{nil, Overrides{ContextTokens: str("4096.5")}, []string{"chat.context_tokens", "--context-tokens"}},
		{nil, Overrides{ContextTokens: str("+4096")}, []string{"chat.context_tokens", "--context-tokens"}},
		{nil, Overrides{ContextTokens: str("0x1000")}, []string{"chat.context_tokens", "--context-tokens"}},
		{nil, Overrides{ContextTokens: str("99999999999999999999999")}, []string{"chat.context_tokens", "--context-tokens"}},
		{nil, Overrides{ContextTokens: str("")}, []string{"chat.context_tokens", "--context-tokens"}},
		// The tokenizer is one of three names, in their canonical form.
		{map[string]string{"IDXR_TOKENIZER": "icu"}, Overrides{}, []string{"search.tokenizer", "english, unicode, trigram", "IDXR_TOKENIZER"}},
		{nil, Overrides{Tokenizer: str("Trigram")}, []string{"search.tokenizer", "--tokenizer"}},
		{nil, Overrides{Tokenizer: str("porter unicode61', content='")}, []string{"search.tokenizer", "--tokenizer"}},
		{map[string]string{"IDXR_TOKENIZER": "unicode"}, Overrides{Tokenizer: str("ngram")}, []string{"ngram", "--tokenizer"}},
		// rerank-diversity-expansion 3.1: re-ranking is off or on, as written.
		{map[string]string{"IDXR_RERANK": "yes"}, Overrides{}, []string{"search.rerank", "off, on", "IDXR_RERANK"}},
		{nil, Overrides{Rerank: str("On")}, []string{"search.rerank", "--rerank"}},
		{nil, Overrides{Rerank: str("true")}, []string{"search.rerank", "off, on", "--rerank"}},

		{map[string]string{"IDXR_RERANK": "on"}, Overrides{Rerank: str("1")}, []string{"search.rerank", "--rerank"}},
		// embedding-estimate, task 1.1: the price is a plain number of dollars
		// from 0 up. Anything else names the setting and where it was set.
		{map[string]string{"IDXR_EMBED_PRICE": "-0.02"}, Overrides{}, []string{"search.embedding_price_per_million", "-0.02", "IDXR_EMBED_PRICE"}},
		{nil, Overrides{EmbeddingPrice: str("-1")}, []string{"search.embedding_price_per_million", "--embed-price"}},
		{nil, Overrides{EmbeddingPrice: str("1000000.01")}, []string{"search.embedding_price_per_million", "1000000", "--embed-price"}},
		{map[string]string{"IDXR_EMBED_PRICE": "cheap"}, Overrides{}, []string{"search.embedding_price_per_million", "not a number", "IDXR_EMBED_PRICE"}},
		{nil, Overrides{EmbeddingPrice: str("$0.02")}, []string{"search.embedding_price_per_million", "--embed-price"}},
		{nil, Overrides{EmbeddingPrice: str("0,02")}, []string{"search.embedding_price_per_million", "--embed-price"}},
		{nil, Overrides{EmbeddingPrice: str("NaN")}, []string{"search.embedding_price_per_million", "--embed-price"}},
		{nil, Overrides{EmbeddingPrice: str("nan")}, []string{"search.embedding_price_per_million", "--embed-price"}},
		{nil, Overrides{EmbeddingPrice: str("Inf")}, []string{"search.embedding_price_per_million", "--embed-price"}},
		{nil, Overrides{EmbeddingPrice: str("+Inf")}, []string{"search.embedding_price_per_million", "--embed-price"}},
		{nil, Overrides{EmbeddingPrice: str("-inf")}, []string{"search.embedding_price_per_million", "--embed-price"}},
		{nil, Overrides{EmbeddingPrice: str("infinity")}, []string{"search.embedding_price_per_million", "--embed-price"}},
		{nil, Overrides{EmbeddingPrice: str("2e-2")}, []string{"search.embedding_price_per_million", "--embed-price"}},
		{nil, Overrides{EmbeddingPrice: str("1e999")}, []string{"search.embedding_price_per_million", "--embed-price"}},
		{nil, Overrides{EmbeddingPrice: str("0x1p-2")}, []string{"search.embedding_price_per_million", "--embed-price"}},
		{nil, Overrides{EmbeddingPrice: str("1_000")}, []string{"search.embedding_price_per_million", "--embed-price"}},
		{nil, Overrides{EmbeddingPrice: str("+0.02")}, []string{"search.embedding_price_per_million", "--embed-price"}},
		{nil, Overrides{EmbeddingPrice: str(".5")}, []string{"search.embedding_price_per_million", "--embed-price"}},
		{nil, Overrides{EmbeddingPrice: str("5.")}, []string{"search.embedding_price_per_million", "--embed-price"}},
		{nil, Overrides{EmbeddingPrice: str("0.02 USD")}, []string{"search.embedding_price_per_million", "--embed-price"}},
		{nil, Overrides{EmbeddingPrice: str(strings.Repeat("9", 400))}, []string{"search.embedding_price_per_million", "--embed-price"}},
		{nil, Overrides{EmbeddingPrice: str("")}, []string{"search.embedding_price_per_million", "--embed-price"}},
		{map[string]string{"IDXR_EMBED_PRICE": "0.02"}, Overrides{EmbeddingPrice: str("lots")}, []string{"lots", "--embed-price"}},
		// The flag is what is used, so the flag is what is blamed.
		{map[string]string{"IDXR_CONTEXT_TOKENS": "4096"}, Overrides{ContextTokens: str("many")}, []string{"many", "--context-tokens"}},
	}
	for _, c := range cases {
		_, err := Apply(base(), env(c.env), c.o)
		if err == nil {
			t.Errorf("%v %+v was accepted", c.env, c.o)
			continue
		}
		for _, want := range c.want {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%v: %q lacks %q", c.env, err, want)
			}
		}
	}
	// A bad value in the file is not blamed on a variable that set another.
	bad := base()
	bad.Search.Mode = "fuzzy"
	_, err := Apply(bad, env(map[string]string{"IDXR_CHAT": "local"}), Overrides{})
	if err == nil || strings.Contains(err.Error(), "set by") {
		t.Fatalf("%v", err)
	}
}

// Token budgeting, task 2.2: 0 is automatic and is accepted, a positive
// number is used, a flag overrides its variable even when the variable cannot
// be read, and a value that is not a number is cleaned before it is quoted.
func TestApplyContextTokens(t *testing.T) {
	for _, c := range []struct {
		env  string
		flag *string
		want int
	}{
		{"", nil, 0},
		{"0", nil, 0},
		{"8192", nil, 8192},
		{" 8192 ", nil, 8192},
		{"", str("1000000"), 1000000},
		{"8192", str("0"), 0},
		{"lots", str("4096"), 4096},
		{"-5", str("4096"), 4096},
	} {
		got, err := Apply(base(), env(map[string]string{"IDXR_CONTEXT_TOKENS": c.env}), Overrides{ContextTokens: c.flag})
		if err != nil || got.Chat.ContextTokens != c.want {
			t.Errorf("env %q, flag %v: %d, %v; want %d", c.env, c.flag, got.Chat.ContextTokens, err, c.want)
		}
	}
	// The file's value stays when nothing overrides it.
	with := base()
	with.Chat.ContextTokens = 16384
	if got, err := Apply(with, env(nil), Overrides{}); err != nil || got.Chat.ContextTokens != 16384 {
		t.Fatalf("%d, %v", got.Chat.ContextTokens, err)
	}
	// A value that cannot be read leaves the setting as the file had it.
	got, err := Apply(with, env(map[string]string{"IDXR_CONTEXT_TOKENS": "lots"}), Overrides{})
	if err == nil || got.Chat.ContextTokens != 16384 {
		t.Fatalf("%d, %v", got.Chat.ContextTokens, err)
	}
	// What is quoted back is escaped and short: the value can come from the
	// environment, and the message is printed.
	_, err = Apply(base(), env(map[string]string{"IDXR_CONTEXT_TOKENS": "\x1b[2J" + strings.Repeat("9", 500) + "x"}), Overrides{})
	_, err2 := Apply(base(), nil, Overrides{ContextTokens: str("[2J" + strings.Repeat("z", 500))})
	for _, e := range []error{err, err2} {
		if e == nil || strings.ContainsAny(e.Error(), "") || len(e.Error()) > 200 {
			t.Fatalf("%q", e)
		}
	}
}

// The overlay reads its own variables and nothing else: not the API key, and
// not a variable the file names.
func TestApplyReadsOnlyItsOwnVariables(t *testing.T) {
	allowed := map[string]bool{}
	for _, n := range EnvNames() {
		allowed[n] = true
	}
	read := func(k string) string {
		if !allowed[k] {
			t.Errorf("Apply read %s", k)
		}
		return ""
	}
	if _, err := Apply(base(), read, Overrides{}); err != nil {
		t.Fatal(err)
	}
	Sources(read, Overrides{})
	// The credential names cannot be set from outside the file.
	for _, n := range EnvNames() {
		if strings.Contains(n, "KEY") || strings.Contains(n, "CREDENTIAL") || strings.Contains(n, "KEYRING") {
			t.Errorf("%s sets a credential", n)
		}
	}
}

// embedding-estimate, task 1.1: 0 is "not set" and is accepted, a positive
// number is used, a flag overrides its variable even when the variable cannot
// be read, and a value that is not a number is cleaned before it is quoted.
func TestApplyEmbeddingPrice(t *testing.T) {
	for _, c := range []struct {
		env  string
		flag *string
		want float64
	}{
		{"", nil, 0},
		{"0", nil, 0},
		{"0.00", nil, 0},
		{"-0", nil, 0},
		{"-0.0", nil, 0},
		{"0.02", nil, 0.02},
		{" 0.13 ", nil, 0.13},
		{"2", nil, 2},
		{"", str("1000000"), 1000000},
		{"", str("0.0000001"), 0.0000001},
		{"0.02", str("0"), 0},
		{"cheap", str("0.13"), 0.13},
		{"-5", str("0.13"), 0.13},
	} {
		got, err := Apply(base(), env(map[string]string{"IDXR_EMBED_PRICE": c.env}), Overrides{EmbeddingPrice: c.flag})
		if err != nil || got.Search.EmbeddingPricePerMillion != c.want {
			t.Errorf("env %q, flag %v: %v, %v; want %v", c.env, c.flag, got.Search.EmbeddingPricePerMillion, err, c.want)
		}
		// Zero is written as 0, never as -0.
		if math.Signbit(got.Search.EmbeddingPricePerMillion) {
			t.Errorf("env %q, flag %v: negative zero", c.env, c.flag)
		}
	}
	// The file's value stays when nothing overrides it, and when a value
	// that cannot be read is given.
	with := base()
	with.Search.EmbeddingPricePerMillion = 0.13
	if got, err := Apply(with, env(nil), Overrides{}); err != nil || got.Search.EmbeddingPricePerMillion != 0.13 {
		t.Fatalf("%v, %v", got.Search.EmbeddingPricePerMillion, err)
	}
	got, err := Apply(with, env(map[string]string{"IDXR_EMBED_PRICE": "cheap"}), Overrides{})
	if err == nil || got.Search.EmbeddingPricePerMillion != 0.13 {
		t.Fatalf("%v, %v", got.Search.EmbeddingPricePerMillion, err)
	}
	// Setting the price changes no other setting.
	got, err = Apply(with, nil, Overrides{EmbeddingPrice: str("0.5")})
	want := with
	want.Search.EmbeddingPricePerMillion = 0.5
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%v\n%+v\n%+v", err, got, want)
	}
	// What is quoted back is escaped and short: the value can come from the
	// environment, and the message is printed.
	_, err = Apply(base(), env(map[string]string{"IDXR_EMBED_PRICE": "\x1b[2J" + strings.Repeat("9", 500) + "x"}), Overrides{})
	_, err2 := Apply(base(), nil, Overrides{EmbeddingPrice: str("\x1b]0;title\x07" + strings.Repeat("z", 500))})
	for _, e := range []error{err, err2} {
		if e == nil || strings.ContainsAny(e.Error(), "\x1b\x07") || len(e.Error()) > 220 {
			t.Fatalf("%q", e)
		}
	}
}
