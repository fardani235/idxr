// Package vecindex finds the stored vectors nearest to a query. It puts one
// interface in front of three ways of doing that, and chooses between them
// from the size of the corpus:
//
//   - Memory: every vector in memory, scanned exactly. The fastest, and the
//     only one whose memory grows with the corpus, so it is used only for a
//     small one.
//   - Exact: the same exact scan, reading the vectors from the index file in
//     pages. Its memory is a few pages whatever the corpus holds, and its
//     ranking is the one Memory gives.
//   - IVF: an approximate index, an inverted file. The vectors are grouped
//     into lists around k-means centroids during indexing; a query reads only
//     the lists whose centroids are nearest to it and scores those vectors
//     exactly. It can miss a near vector that sits in a list it did not read.
//
// The approximate index is built by the indexer (index.Store.BuildVectorIndex)
// and only read here.
package vecindex

import (
	"context"
	"errors"

	"idxr/internal/index"
	"idxr/internal/vec"
)

// Kind names an implementation.
type Kind string

const (
	Memory Kind = index.VectorKindMemory // the exact scan, all vectors in memory
	Exact  Kind = index.VectorKindExact  // the exact scan, read from disk in pages
	IVF    Kind = index.VectorKindIVF    // the approximate inverted file
)

// Index ranks the stored vectors against a query.
type Index interface {
	// TopK returns the k vectors most similar to query with a cosine of at
	// least minScore, best first, ties broken by chunk id.
	TopK(ctx context.Context, query []float32, k int, minScore float32) ([]vec.Scored, error)
	// Dims is the size of the stored vectors, and so of a query.
	Dims() int
	// Len is the number of stored vectors when the index was opened.
	Len() int
	Kind() Kind
	// Close ends the use of the index. The store stays open.
	Close() error
}

// Options are the sizes an index is chosen and read with. A zero field means
// its default.
type Options struct {
	MemoryMax int // the most vectors held in memory: 50,000
	ExactMax  int // the most vectors scanned exactly from disk: 100,000
	Page      int // vectors per read: 1,024
	Probes    int // lists read per query of the approximate index: 16
	Workers   int // goroutines that read and score: GOMAXPROCS
}

// Defaults returns the options this build uses.
func Defaults() Options { return fromLimits(index.DefaultVectorLimits()) }

func fromLimits(l index.VectorLimits) Options {
	return Options{MemoryMax: l.MemoryMax, ExactMax: l.ExactMax, Page: l.Page, Probes: l.Probes, Workers: l.Workers}
}

func (o Options) limits() index.VectorLimits {
	return index.VectorLimits{MemoryMax: o.MemoryMax, ExactMax: o.ExactMax, Page: o.Page, Probes: o.Probes, Workers: o.Workers}
}

// Open chooses the index for the vectors st describes and opens it. The
// choice is the one index.Store.PlanVectors makes, which is also what the
// indexing summary and the doctor report.
//
// An approximate index that cannot be read is not an error: the exact scan
// from disk answers instead, as it does when there is none.
func Open(store *index.Store, st index.EmbeddingState, o Options) (Index, error) {
	if store == nil {
		return nil, errors.New("no index is open")
	}
	ctx := context.Background()
	limits := o.limits().Filled()
	o = fromLimits(limits)
	plan, err := store.PlanVectors(ctx, st, limits)
	if err != nil {
		return nil, err
	}
	switch plan.Kind {
	case index.VectorKindNone, index.VectorKindMemory:
		set, err := store.Vectors(ctx)
		if err != nil {
			return nil, err
		}
		return &memory{set: set}, nil
	case index.VectorKindIVF:
		if ivf, err := openIVF(ctx, store, st, plan, o); err == nil {
			return ivf, nil
		}
	}
	return &disk{store: store, dims: st.Dims, n: st.Vectors, o: o}, nil
}

// Close has nothing to release in any of the three: none holds a file or a
// connection of its own, and the memory goes when the index is dropped. It
// deliberately does not make a later query fail. The engine closes its index
// when the corpus was indexed again, possibly while a question is still
// being answered; that question finishes against the index it started with.

// memory is the exact scan over a set held in memory.
type memory struct{ set *vec.Set }

func (m *memory) TopK(ctx context.Context, query []float32, k int, minScore float32) ([]vec.Scored, error) {
	return m.set.TopK(ctx, query, k, minScore)
}
func (m *memory) Dims() int    { return m.set.Dims }
func (m *memory) Len() int     { return m.set.Len() }
func (m *memory) Kind() Kind   { return Memory }
func (m *memory) Close() error { return nil }
