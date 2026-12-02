package settings

import "testing"

func TestDefaultsMatchDesign(t *testing.T) {
	d := Default()
	want := Settings{ChunkMaxChars: 1500, ChunkOverlap: 200, MinPageChars: 40, MinFileLetters: 40, EmbeddingModel: "nomic-embed-text"}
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
		{ChunkMaxChars: 10, ChunkOverlap: 0},
		{ChunkMaxChars: 1500, ChunkOverlap: 1500},
		{ChunkMaxChars: 1500, ChunkOverlap: -1},
		{ChunkMaxChars: 1 << 30, ChunkOverlap: 0},
		{ChunkMaxChars: 1500, ChunkOverlap: 200, MinPageChars: -1},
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
