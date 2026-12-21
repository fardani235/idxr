package search

import (
	"context"
	"math"
	"slices"
	"sort"
	"strings"

	"idxr/internal/gdocs"
	"idxr/internal/index"
	"idxr/internal/pgsource"
	"idxr/internal/web"
)

// managedFolders are the folders other commands write into the indexed
// folder: saved web pages, Google Docs copies, Drive PDFs, and database rows.
// Between files of equal rank, one outside them is preferred as the
// representative of a duplicate group, being the original more often.
var managedFolders = []string{web.Folder, gdocs.Folder, gdocs.PDFFolder, pgsource.Folder}

// inManagedFolder reports whether path, relative to the indexed folder with
// forward slashes, is inside one of the managed folders.
func inManagedFolder(path string) bool {
	top, _, _ := strings.Cut(path, "/")
	for _, f := range managedFolders {
		if top == f {
			return true
		}
	}
	return false
}

// sketchReader reads the stored sketches of files. *index.Store is one.
type sketchReader interface {
	FileSketches(ctx context.Context, paths []string) (map[string]index.Sketch, error)
}

// SuppressDuplicates sets aside the candidates of files that are copies of a
// better-ranked file, before the caps, the diversity order, and any
// re-ranking see them.
//
// The files are ordered by their best candidate: by its score, then a file
// outside the managed folders first, then by path. The first file in that
// order that has a sketch and is in no group represents a new group, and
// every later file with a sketch that is near-identical to it joins it. A
// file joins a group only through its representative, never through another
// member, so a chain of similar files does not gather unrelated ones. A file
// without a sketch, being short or unsketched, is kept and represents
// nothing.
//
// kept and suppressed are in the order of hits, which is the fused order.
// hits is not changed.
func SuppressDuplicates(hits []Hit, sketches map[string]index.Sketch) (kept, suppressed []Hit) {
	if len(hits) == 0 || len(sketches) < 2 {
		return hits, nil
	}
	type file struct {
		path  string
		score float64
	}
	var files []file
	seen := map[string]bool{}
	for _, h := range hits {
		if !seen[h.Path] {
			seen[h.Path] = true
			// hits is best first, so the first candidate of a file is its
			// best. A score that is not a number ranks last.
			score := h.Score
			if math.IsNaN(score) {
				score = math.Inf(-1)
			}
			files = append(files, file{path: h.Path, score: score})
		}
	}
	if len(files) < 2 {
		return hits, nil
	}
	sort.SliceStable(files, func(i, j int) bool {
		a, b := files[i], files[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if ma, mb := inManagedFolder(a.path), inManagedFolder(b.path); ma != mb {
			return mb
		}
		return a.path < b.path
	})
	var reps []index.Sketch
	copyOf := map[string]bool{}
	for _, f := range files {
		sk, ok := sketches[f.path]
		if !ok {
			continue
		}
		joined := false
		for i := range reps {
			if reps[i].NearIdentical(&sk) {
				joined = true
				break
			}
		}
		if joined {
			copyOf[f.path] = true
		} else {
			reps = append(reps, sk)
		}
	}
	if len(copyOf) == 0 {
		return hits, nil
	}
	kept = make([]Hit, 0, len(hits))
	for _, h := range hits {
		if copyOf[h.Path] {
			suppressed = append(suppressed, h)
		} else {
			kept = append(kept, h)
		}
	}
	return kept, suppressed
}

// suppressDuplicates reads the sketches of the files among hits and sets
// aside the copies; see SuppressDuplicates. A failure to read the sketches
// keeps every candidate: grouping is a refinement, and the search is sound
// without it. The one error returned is an ended ctx.
func suppressDuplicates(ctx context.Context, store sketchReader, hits []Hit) (kept, suppressed []Hit, err error) {
	if store == nil || len(hits) < 2 {
		return hits, nil, nil
	}
	paths := make([]string, 0, len(hits))
	seen := map[string]bool{}
	for _, h := range hits {
		if !seen[h.Path] {
			seen[h.Path] = true
			paths = append(paths, h.Path)
		}
	}
	if len(paths) < 2 {
		return hits, nil, nil
	}
	sketches, err := store.FileSketches(ctx, paths)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, nil, cerr
		}
		return hits, nil, nil
	}
	kept, suppressed = SuppressDuplicates(hits, sketches)
	return kept, suppressed, nil
}

// mergeByRank merges two lists that are each in the order of ranked into one
// list in that order. A hit is placed by its chunk's position in ranked; one
// not in ranked goes after those that are, in its list's order.
//
// The result is a new slice: it shares no memory with a or b.
func mergeByRank(ranked, a, b []Hit) []Hit {
	if len(a) == 0 || len(b) == 0 {
		return slices.Concat(a, b)
	}
	pos := make(map[int64]int, len(ranked))
	for i, h := range ranked {
		if _, ok := pos[h.ChunkID]; !ok {
			pos[h.ChunkID] = i
		}
	}
	rank := func(h Hit) int {
		if p, ok := pos[h.ChunkID]; ok {
			return p
		}
		return len(ranked)
	}
	out := make([]Hit, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		if rank(b[j]) < rank(a[i]) {
			out = append(out, b[j])
			j++
		} else {
			out = append(out, a[i])
			i++
		}
	}
	out = append(out, a[i:]...)
	return append(out, b[j:]...)
}
