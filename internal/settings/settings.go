// Package settings holds the tunable values that shape the index. They live
// in one struct and are recorded in the index metadata, so changing one is a
// rebuild and not a code change.
package settings

import (
	"errors"
	"fmt"
)

// DefaultEmbeddingModel is the local embedding model named in the setup
// screen's install command.
const DefaultEmbeddingModel = "nomic-embed-text"

// Settings are the chunking and embedding parameters. Sizes count Unicode
// characters, not bytes.
type Settings struct {
	// ChunkMaxChars is the largest chunk. A section or page above it is
	// divided.
	ChunkMaxChars int
	// ChunkOverlap is the number of characters two adjacent parts of a
	// divided section share.
	ChunkOverlap int
	// MinPageChars is the minimum number of non-space characters a PDF page
	// needs to produce chunks.
	MinPageChars int
	// MinFileLetters is the minimum number of letters a whole file needs to
	// produce chunks.
	MinFileLetters int
	// EmbeddingModel names the model used for meaning-based search.
	EmbeddingModel string
}

// Default returns the starting values from design.md.
func Default() Settings {
	return Settings{
		ChunkMaxChars:  1500,
		ChunkOverlap:   200,
		MinPageChars:   40,
		MinFileLetters: 40,
		EmbeddingModel: DefaultEmbeddingModel,
	}
}

// Bounds keep a hand-edited configuration from producing a degenerate index.
const (
	MinChunkMaxChars = 200
	MaxChunkMaxChars = 20000
)

// Validate rejects values that cannot produce a sound index.
func (s Settings) Validate() error {
	if s.ChunkMaxChars < MinChunkMaxChars || s.ChunkMaxChars > MaxChunkMaxChars {
		return fmt.Errorf("chunk size %d is outside %d..%d", s.ChunkMaxChars, MinChunkMaxChars, MaxChunkMaxChars)
	}
	if s.ChunkOverlap < 0 || s.ChunkOverlap*2 > s.ChunkMaxChars {
		return fmt.Errorf("chunk overlap %d must be between 0 and half the chunk size %d", s.ChunkOverlap, s.ChunkMaxChars)
	}
	if s.MinPageChars < 0 || s.MinFileLetters < 0 {
		return errors.New("minimum text values cannot be negative")
	}
	return nil
}

// ChunkFingerprint identifies the values that decide chunk boundaries. The
// embedding model is tracked separately, because changing it invalidates only
// the vectors and not the chunks.
func (s Settings) ChunkFingerprint() string {
	return fmt.Sprintf("v1;max=%d;overlap=%d;minpage=%d;minfile=%d",
		s.ChunkMaxChars, s.ChunkOverlap, s.MinPageChars, s.MinFileLetters)
}
