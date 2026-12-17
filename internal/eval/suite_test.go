// Package eval measures retrieval and answer quality over the fixed corpus in
// testdata/eval. It holds tests only: the corpus run is built with the eval
// build tag (make eval), and the tests without the tag use temporary corpora,
// a scripted chat, and no model.
//
// This file is the corpus side: the judgments and their loader, the temporary
// copy of the notes, and the index over it.
package eval

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"idxr/internal/extract"
	"idxr/internal/index"
	"idxr/internal/safetext"
	"idxr/internal/search"
	"idxr/internal/settings"
)

// Bounds on what the loader reads. The files are fixtures, so a value past
// one of these is a mistake, and the loader says so instead of reading on.
const (
	maxJudgmentBytes = 1 << 20
	maxQuestions     = 500
	maxQuestionBytes = 500
	maxNoteBytes     = 1 << 20
	maxBaselineBytes = 1 << 20
)

// evalOptions are the retrieval options of every evaluation run: the
// program's own. The sources are capped and at most six, as in the chat, and
// the relevance floor is the one of the embedding model that produced the
// vectors, as the session chooses it; nothing here names a floor.
var evalOptions = search.DefaultOptions()

// recallDepth is how many passages recall and the reciprocal rank look at:
// the candidates of a search, which are its first passages in fused order,
// before the caps choose the sources.
const recallDepth = search.MaxCandidates

// idRE is what a question id may be. An id is written to the result file and
// to the test log.
var idRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// judgment is one judged question: the paths that hold its answer, relative
// to the notes folder with forward slashes, or none when it has no answer.
type judgment struct {
	ID         string   `json:"id"`
	Question   string   `json:"question"`
	Paths      []string `json:"paths"`
	Answerable bool     `json:"answerable"`
}

// judgments is judgments.json. Comment is prose for the reader: JSON has no
// comment syntax, and the file lists the words reserved for the unanswerable
// questions there.
type judgments struct {
	Comment   string     `json:"comment"`
	Questions []judgment `json:"questions"`
}

// shown makes a value from a fixture or a backend safe for an error message
// and the test log.
func shown(s string) string { return safetext.Truncate(safetext.Line(s), 200) }

// readLimited reads a regular file under root, and refuses one over limit.
func readLimited(root *os.Root, name string, limit int64) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", shown(name))
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", shown(name), limit)
	}
	return data, nil
}

// decodeStrict decodes one JSON document: an unknown field and anything after
// the document are errors.
func decodeStrict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("text after the JSON document")
	}
	return nil
}

// loadJudgments reads evalDir/judgments.json and checks it against the notes
// in evalDir/notes: unique ids, a question with no filter in it, an existing
// regular file for every judged path, at least one path for an answerable
// question, and none for an unanswerable one. Every read goes through an
// os.Root, so a path cannot name a file outside the notes.
func loadJudgments(evalDir string) (judgments, error) {
	var js judgments
	dir, err := os.OpenRoot(evalDir)
	if err != nil {
		return js, fmt.Errorf("judgments: %w", err)
	}
	defer dir.Close()
	data, err := readLimited(dir, "judgments.json", maxJudgmentBytes)
	if err != nil {
		return js, fmt.Errorf("judgments: %w", err)
	}
	if err := decodeStrict(data, &js); err != nil {
		return js, fmt.Errorf("judgments.json: %w", err)
	}
	notes, err := dir.OpenRoot("notes")
	if err != nil {
		return js, fmt.Errorf("judgments: %w", err)
	}
	defer notes.Close()

	if len(js.Questions) == 0 || len(js.Questions) > maxQuestions {
		return js, fmt.Errorf("judgments.json: %d questions; want 1 to %d", len(js.Questions), maxQuestions)
	}
	seen := map[string]bool{}
	answerable, unanswerable := 0, 0
	for i, q := range js.Questions {
		if !idRE.MatchString(q.ID) {
			return js, fmt.Errorf("judgments.json: question %d has the id %q; want lower-case letters, digits, and hyphens", i+1, shown(q.ID))
		}
		if seen[q.ID] {
			return js, fmt.Errorf("judgments.json: the id %q is used twice", q.ID)
		}
		seen[q.ID] = true
		if strings.TrimSpace(q.Question) == "" || len(q.Question) > maxQuestionBytes {
			return js, fmt.Errorf("judgments.json: %s: the question is empty or longer than %d bytes", q.ID, maxQuestionBytes)
		}
		// A filter would narrow the search behind the metric's back.
		if text, f, err := search.Parse(q.Question); err != nil || !f.Empty() || text != q.Question {
			return js, fmt.Errorf("judgments.json: %s: the question holds a search filter", q.ID)
		}
		if !q.Answerable {
			unanswerable++
			if len(q.Paths) != 0 {
				return js, fmt.Errorf("judgments.json: %s is unanswerable and names the path %q", q.ID, shown(q.Paths[0]))
			}
			continue
		}
		answerable++
		if len(q.Paths) == 0 {
			return js, fmt.Errorf("judgments.json: %s is answerable and names no path", q.ID)
		}
		paths := map[string]bool{}
		for _, p := range q.Paths {
			if p == "" || p != path.Clean(p) || strings.Contains(p, `\`) || !filepath.IsLocal(filepath.FromSlash(p)) {
				return js, fmt.Errorf("judgments.json: %s: %q is not a path inside the notes", q.ID, shown(p))
			}
			if paths[p] {
				return js, fmt.Errorf("judgments.json: %s names %q twice", q.ID, shown(p))
			}
			paths[p] = true
			info, err := notes.Lstat(filepath.FromSlash(p))
			if err != nil || !info.Mode().IsRegular() {
				return js, fmt.Errorf("judgments.json: %s: the judged path %q is not a note in the corpus", q.ID, shown(p))
			}
		}
	}
	if answerable == 0 || unanswerable == 0 {
		return js, fmt.Errorf("judgments.json: %d answerable and %d unanswerable questions; want at least one of each", answerable, unanswerable)
	}
	return js, nil
}

// copyTree copies the regular files under src into dst, which it creates. A
// link or any other kind of entry is an error: the corpus is plain notes.
func copyTree(src, dst string) error {
	in, err := os.OpenRoot(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	out, err := os.OpenRoot(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	return fs.WalkDir(in.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == "." {
			return err
		}
		name := filepath.FromSlash(p)
		if d.IsDir() {
			return out.MkdirAll(name, 0o755)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", shown(p))
		}
		data, err := readLimited(in, name, maxNoteBytes)
		if err != nil {
			return err
		}
		return out.WriteFile(name, data, 0o644)
	})
}

// writeFileAtomic writes name under root through a new file beside it and a
// rename, so a reader never sees half a file and a link at name is replaced,
// not followed. root refuses a path that leaves it.
func writeFileAtomic(root *os.Root, name string, data []byte) error {
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	tmp := name + ".tmp-" + hex.EncodeToString(nonce[:])
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Rename(tmp, name)
	}
	if err != nil {
		root.Remove(tmp)
	}
	return err
}

// corpus is an index over one folder of notes and the engine that searches
// it.
type corpus struct {
	dir    string // the resolved folder
	store  *index.Store
	engine *search.Engine
}

// openCorpus indexes dir into a new index under cacheBase and returns it with
// an engine that uses evalOptions. emb is nil for keyword-only retrieval. A
// file the indexer could not read is an error: every note of an evaluation
// corpus has to be in the index.
func openCorpus(ctx context.Context, cacheBase, dir string, emb index.Embedder) (*corpus, error) {
	rootPath, err := index.ResolveRoot(dir)
	if err != nil {
		return nil, err
	}
	cacheDir, file := index.Location(cacheBase, rootPath)
	if err := index.CheckOutside(rootPath, cacheDir); err != nil {
		return nil, err
	}
	store, err := index.Open(file)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		store.Close()
		return nil, err
	}
	defer root.Close()
	set := settings.Default()
	if emb != nil {
		set.EmbeddingModel = emb.Model()
	}
	ix := &index.Indexer{Store: store, Root: root, RootPath: rootPath, Settings: set, Embedder: emb, OCR: extract.NoOCR()}
	sum, err := ix.Run(ctx)
	switch {
	case err != nil:
	case sum.Cancelled:
		err = errors.New("indexing was cancelled")
	case sum.EmbedError != "":
		err = fmt.Errorf("embedding failed: %s", shown(sum.EmbedError))
	case len(sum.Problems) > 0:
		err = fmt.Errorf("%d files could not be indexed, the first is %s", len(sum.Problems), shown(sum.Problems[0].Path))
	case sum.Chunks == 0:
		err = errors.New("the corpus has no passage")
	}
	if err != nil {
		store.Close()
		return nil, fmt.Errorf("index the corpus: %w", err)
	}
	return &corpus{
		dir:    rootPath,
		store:  store,
		engine: &search.Engine{Store: store, Embedder: emb, Options: evalOptions},
	}, nil
}

func (c *corpus) Close() {
	c.engine.Invalidate()
	c.store.Close()
}

// checkUnanswerable enforces the rule for the questions with no answer: the
// keyword engine finds nothing for any of them. It always searches without an
// embedder, whatever the corpus was indexed with, because the rule is about
// the words.
func checkUnanswerable(ctx context.Context, c *corpus, js judgments) error {
	keyword := &search.Engine{Store: c.store, Options: evalOptions}
	for _, q := range js.Questions {
		if q.Answerable {
			continue
		}
		res, err := keyword.SearchQuery(ctx, search.Query{Text: q.Question})
		if err != nil {
			return fmt.Errorf("judgments.json: %s: %w", q.ID, err)
		}
		if hits := append(res.Candidates[:len(res.Candidates):len(res.Candidates)], res.Hits...); len(hits) > 0 {
			return fmt.Errorf("judgments.json: %s is unanswerable, and keyword search finds its words in %s; use words that do not occur in the corpus", q.ID, shown(hits[0].Path))
		}
	}
	return nil
}

// suite is a loaded evaluation: the judgments and the index over a temporary
// copy of the notes.
type suite struct {
	judgments judgments
	corpus    *corpus
}

// loadSuite loads evalDir: it checks the judgments, copies the notes into
// workDir, indexes the copy into workDir, and checks the unanswerable rule.
// The judged corpus is only read. prepare, when set, changes the copy before
// it is indexed.
func loadSuite(ctx context.Context, evalDir, workDir string, emb index.Embedder, prepare func(notes string) error) (*suite, error) {
	js, err := loadJudgments(evalDir)
	if err != nil {
		return nil, err
	}
	notes := filepath.Join(workDir, "notes")
	if err := copyTree(filepath.Join(evalDir, "notes"), notes); err != nil {
		return nil, fmt.Errorf("copy the corpus: %w", err)
	}
	if prepare != nil {
		if err := prepare(notes); err != nil {
			return nil, err
		}
	}
	c, err := openCorpus(ctx, filepath.Join(workDir, "cache"), notes, emb)
	if err != nil {
		return nil, err
	}
	if err := checkUnanswerable(ctx, c, js); err != nil {
		c.Close()
		return nil, err
	}
	return &suite{judgments: js, corpus: c}, nil
}

// findRepoRoot walks up from start to the directory that holds go.mod.
func findRepoRoot(start string) (string, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	for {
		if info, err := os.Lstat(filepath.Join(dir, "go.mod")); err == nil && info.Mode().IsRegular() {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no go.mod above %s", shown(start))
		}
		dir = parent
	}
}
