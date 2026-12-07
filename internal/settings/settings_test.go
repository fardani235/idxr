package settings

import (
	"strings"
	"testing"

	"idxr/internal/tokenizer"
)

func TestDefaultsMatchDesign(t *testing.T) {
	d := Default()
	want := Settings{ChunkMaxChars: 1500, ChunkOverlap: 200, MinPageChars: 40, MinFileLetters: 40, EmbeddingModel: "nomic-embed-text", Tokenizer: tokenizer.English}
	if d != want {
		t.Fatalf("defaults = %+v, want %+v", d, want)
	}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := d.ChunkFingerprint(); got != "v1;max=1500;overlap=200;minpage=40;minfile=40" {
		t.Fatalf("fingerprint = %q", got)
	}
}

func TestValidateRejectsDegenerateValues(t *testing.T) {
	for _, s := range []Settings{
		{ChunkMaxChars: 10, ChunkOverlap: 0, Tokenizer: tokenizer.English},
		{ChunkMaxChars: 1500, ChunkOverlap: 1500, Tokenizer: tokenizer.English},
		{ChunkMaxChars: 1500, ChunkOverlap: -1, Tokenizer: tokenizer.English},
		{ChunkMaxChars: 1 << 30, ChunkOverlap: 0, Tokenizer: tokenizer.English},
		{ChunkMaxChars: 1500, ChunkOverlap: 200, MinPageChars: -1, Tokenizer: tokenizer.English},
		// No tokenizer, and one that is not a tokenizer.
		{ChunkMaxChars: 1500, ChunkOverlap: 200},
		{ChunkMaxChars: 1500, ChunkOverlap: 200, Tokenizer: "klingon"},
		{ChunkMaxChars: 1500, ChunkOverlap: 200, Tokenizer: "English"},
		{ChunkMaxChars: 1500, ChunkOverlap: 200, Tokenizer: "porter unicode61', content='"},
	} {
		if s.Validate() == nil {
			t.Errorf("Validate(%+v) accepted", s)
		}
	}
}

func TestFingerprintIgnoresEmbeddingModel(t *testing.T) {
	a, b := Default(), Default()
	b.EmbeddingModel = "other"
	if a.ChunkFingerprint() != b.ChunkFingerprint() {
		t.Fatal("embedding model must not change the chunk fingerprint")
	}
	b.ChunkOverlap = 100
	if a.ChunkFingerprint() == b.ChunkFingerprint() {
		t.Fatal("overlap must change the chunk fingerprint")
	}
}

func TestValidateNamesTheTokenizer(t *testing.T) {
	for _, typ := range tokenizer.All() {
		s := Default()
		s.Tokenizer = typ
		if err := s.Validate(); err != nil {
			t.Errorf("%s: %v", typ, err)
		}
	}
	s := Default()
	s.Tokenizer = ""
	err := s.Validate()
	if err == nil || !strings.Contains(err.Error(), "search tokenizer") || !strings.Contains(err.Error(), tokenizer.Names) {
		t.Fatalf("empty tokenizer: %v", err)
	}
	s.Tokenizer = "x\x1b[2Jy"
	if err = s.Validate(); err == nil || strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("unknown tokenizer: %v", err)
	}
}

// A tokenizer change must not look like a change of chunk settings: that
// would delete every file and passage and embed the corpus again.
func TestFingerprintIgnoresTheTokenizer(t *testing.T) {
	a := Default()
	for _, typ := range tokenizer.All() {
		b := Default()
		b.Tokenizer = typ
		if a.ChunkFingerprint() != b.ChunkFingerprint() {
			t.Fatalf("tokenizer %s changed the chunk fingerprint", typ)
		}
	}
}
