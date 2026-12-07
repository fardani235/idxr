package tokenizer

import (
	"strings"
	"testing"
)

func TestParseAcceptsOnlyTheCanonicalNames(t *testing.T) {
	for _, want := range All() {
		got, err := Parse(want.String())
		if err != nil || got != want || !got.Valid() || got.String() != string(want) {
			t.Errorf("Parse(%q) = %q, %v", want, got, err)
		}
	}
	for _, bad := range []string{
		"", " ", "English", "ENGLISH", " english", "english ", "english\n", "porter", "unicode61", "trigrams",
		"english' , content=''", "trigram case_sensitive 1", "english\x00", "ｅnglish",
	} {
		got, err := Parse(bad)
		if err == nil || got != "" || got.Valid() {
			t.Errorf("Parse(%q) = %q, %v; want an error and the zero value", bad, got, err)
		}
	}
}

func TestTheZeroValueIsNotATokenizer(t *testing.T) {
	var zero Type
	if zero.Valid() || zero.SQL() != "" || zero.String() != "" {
		t.Fatalf("zero value: valid %v, SQL %q", zero.Valid(), zero.SQL())
	}
	if Type("klingon").Valid() || Type("klingon").SQL() != "" {
		t.Fatal("an unknown value has a clause")
	}
	if Default != English {
		t.Fatalf("default %q", Default)
	}
}

func TestTheClauses(t *testing.T) {
	want := map[Type]string{
		English: "porter unicode61 remove_diacritics 2",
		Unicode: "unicode61 remove_diacritics 2",
		Trigram: "trigram case_sensitive 0",
	}
	if len(All()) != len(want) {
		t.Fatalf("All() = %v", All())
	}
	for _, typ := range All() {
		got := typ.SQL()
		if got != want[typ] {
			t.Errorf("%s: SQL %q, want %q", typ, got, want[typ])
		}
		// The clause is placed between single quotes in a table definition.
		if strings.ContainsAny(got, `'";\`) || got == "" {
			t.Errorf("%s: clause %q cannot be quoted safely", typ, got)
		}
	}
	if Names != "english, unicode, trigram" {
		t.Fatalf("Names = %q", Names)
	}
}

// A rejected value is quoted, shortened, and free of control characters, so
// text from a configuration file or an index cannot reach a terminal raw.
func TestTheErrorDoesNotCarryTheValueRaw(t *testing.T) {
	_, err := Parse("x\x1b]0;owned\x07\n" + strings.Repeat("é", 5000))
	if err == nil {
		t.Fatal("accepted")
	}
	msg := err.Error()
	if len(msg) > 300 || strings.ContainsAny(msg, "\x1b\x07\n") || !strings.Contains(msg, Names) {
		t.Fatalf("message %q", msg)
	}
	for _, r := range msg {
		if r > 0x7e || r < 0x20 {
			t.Fatalf("message holds %q: %q", r, msg)
		}
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{"english", "unicode", "trigram", "", "x'", "trigram\x00", "ENGLISH"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got, err := Parse(s)
		if err != nil {
			if got != "" {
				t.Fatalf("error with value %q", got)
			}
			return
		}
		if string(got) != s || !got.Valid() || got.SQL() == "" {
			t.Fatalf("Parse(%q) = %q", s, got)
		}
	})
}
