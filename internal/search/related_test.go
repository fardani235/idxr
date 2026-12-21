package search

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
	"idxr/internal/tokenizer"
)

// relatedNotes are notes about three subjects. The fake embedding puts the
// words of one subject on one dimension, so the notes about prices are near
// each other without sharing their words.
var relatedNotes = map[string]string{
	"pricing.md": "# Pricing\n\nWe decided on usage tiers with a floor. Every account pays a minimum of twenty dollars a month.\n\n" +
		"## Billing\n\nBilling is charged monthly and the cost is priced in dollars, with a minimum charge for money owed.\n",
	"invoices.md": "# Invoices\n\nWhat we charge each customer is the money owed for the month, as billed by finance.\n",
	"costs.md": "# Costs\n\nThe expensive plan costs more: prices and charges are billed with the cost of every tier.\n\n" +
		"## Detail\n\nA price is what a customer pays, and one cost here sits beside a long note on the weather of the hills.\n",
	"deploy.md": "# Deploy\n\nRollback is a redeploy of the previous image tag after a release reaches production, twenty times a month.\n",
	"garden.md": "# Garden\n\nTomatoes need six hours of sun and regular watering through the summer months.\n",
}

// relatedCorpus is the notes, indexed with the fake embedder under the name
// model, or without vectors when model is "".
func relatedCorpus(t *testing.T, files map[string]string, model string) (*corpus, *llmtest.Embedder) {
	t.Helper()
	c := newCorpus(t, files)
	var emb *llmtest.Embedder
	if model != "" {
		emb = &llmtest.Embedder{Name: model, Addr: "http://127.0.0.1:11434"}
		c.ix.Embedder = emb
	}
	c.index(t)
	return c, emb
}

// passageOf is the stored passage of a file under a heading path.
func passageOf(t *testing.T, s *index.Store, path, heading string) index.Hit {
	t.Helper()
	h, err := s.Passage(context.Background(), index.PassageLocator{Path: path, Heading: &heading})
	if err != nil {
		t.Fatalf("passage %s %q: %v", path, heading, err)
	}
	return h
}

func related(t *testing.T, s *index.Store, source index.Hit, min float64) Related {
	t.Helper()
	res, err := FindRelated(context.Background(), s, source, min)
	if err != nil {
		t.Fatalf("related to %s: %v", source.Path, err)
	}
	if res.Source.ChunkID != source.ChunkID {
		t.Fatalf("the source is %+v, want %+v", res.Source, source)
	}
	seen := map[string]bool{}
	for _, h := range res.Hits {
		if h.Path == source.Path || seen[h.Path] {
			t.Fatalf("related holds the cited file or one file twice: %v", relatedPaths(res))
		}
		seen[h.Path] = true
	}
	if len(res.Hits) > RelatedFiles {
		t.Fatalf("%d related files", len(res.Hits))
	}
	return res
}

func relatedPaths(r Related) []string {
	out := []string{}
	for _, h := range r.Hits {
		out = append(out, h.Path)
	}
	return out
}

// rawDB opens the index file of a corpus for a test to change what a run
// stored.
func rawDB(t *testing.T, c *corpus) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(c.store.Path()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func exec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// related-notes 1.1: the stored vector of the cited passage ranks the
// passages of the other files; the cited file is left out, a file is there
// once with its best passage, and no model is asked.
func TestRelatedByMeaning(t *testing.T) {
	c, emb := relatedCorpus(t, relatedNotes, "nomic-embed-text")
	calls, texts := emb.Counts()
	source := passageOf(t, c.store, "pricing.md", "Pricing")

	res := related(t, c.store, source, 0)
	if res.Mode != ModeMeaning || res.Notice != "" {
		t.Fatalf("mode %q, notice %q", res.Mode, res.Notice)
	}
	// Both notes about prices, best first, and neither the cited file's
	// other section nor the notes about something else.
	if got := relatedPaths(res); !reflect.DeepEqual(got, []string{"costs.md", "invoices.md"}) &&
		!reflect.DeepEqual(got, []string{"invoices.md", "costs.md"}) {
		t.Fatalf("related %v", got)
	}
	// The order is the order of the cosines of the stored vectors.
	set, err := c.store.Vectors(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	row := map[int64]int{}
	for i, id := range set.IDs {
		row[id] = i
	}
	cos := func(h index.Hit) float32 {
		v, ok := set.Cosine(row[source.ChunkID], row[h.ChunkID])
		if !ok {
			t.Fatalf("no cosine for %s", h.Path)
		}
		return v
	}
	for i := 1; i < len(res.Hits); i++ {
		if cos(res.Hits[i-1]) < cos(res.Hits[i]) {
			t.Fatalf("not in rank order: %v", relatedPaths(res))
		}
	}
	// One passage per file, and it is the best one of the file.
	for _, h := range res.Hits {
		if h.Path == "costs.md" && h.HeadingPath != "Costs" {
			t.Fatalf("the passage of costs.md is %q, not its best", h.HeadingPath)
		}
		if h.Text == "" || h.Kind != "markdown" || h.FirstLine == 0 || h.CharEnd <= h.CharStart {
			t.Fatalf("a related passage without its fields: %+v", h)
		}
	}
	// Nothing was embedded: the stored vector is the query.
	if after, afterTexts := emb.Counts(); after != calls || afterTexts != texts {
		t.Fatalf("the lookup embedded: %d calls, %d texts", after-calls, afterTexts-texts)
	}

	// The other section of the cited file is its nearest passage, and is
	// never returned, from either section.
	other := passageOf(t, c.store, "pricing.md", "Pricing / Billing")
	if v := cos(other); v < 0.5 {
		t.Fatalf("fixture: the cited file's other section is not near (%v)", v)
	}
	if got := relatedPaths(related(t, c.store, other, 0)); len(got) != 2 {
		t.Fatalf("related to the other section: %v", got)
	}
	// A passage with nothing near it has no related note, which is not an
	// error.
	if res := related(t, c.store, passageOf(t, c.store, "garden.md", "Garden"), 0); len(res.Hits) != 0 || res.Mode != ModeMeaning || res.Notice != "" {
		t.Fatalf("related to the garden: %v %q %q", relatedPaths(res), res.Mode, res.Notice)
	}
}

// related-notes 1.1: the floor is the recorded model's, and a
// search.min_cosine above zero replaces it.
func TestRelatedFloor(t *testing.T) {
	c, _ := relatedCorpus(t, relatedNotes, "nomic-embed-text")
	source := passageOf(t, c.store, "pricing.md", "Pricing")
	auto := relatedPaths(related(t, c.store, source, 0))
	if len(auto) != 2 {
		t.Fatalf("with the model's floor: %v", auto)
	}
	// A floor nothing reaches.
	if got := relatedPaths(related(t, c.store, source, 0.999)); len(got) != 0 {
		t.Fatalf("with a floor of 0.999: %v", got)
	}
	// A floor everything with any likeness reaches: more files than the
	// model's floor lets through.
	low := relatedPaths(related(t, c.store, source, 0.0001))
	if len(low) <= len(auto) || low[0] != auto[0] || low[1] != auto[1] {
		t.Fatalf("with a floor of 0.0001: %v, and %v with the model's", low, auto)
	}
	// A setting that is not a floor is ignored, as EffectiveFloor ignores it.
	for _, bad := range []float64{-1, 1.5} {
		if got := relatedPaths(related(t, c.store, source, bad)); !reflect.DeepEqual(got, auto) {
			t.Fatalf("with the setting %v: %v", bad, got)
		}
	}
	// The floor follows the model the index records.
	t.Cleanup(WithFloorForTest("nomic-embed-text", 0.999))
	if got := relatedPaths(related(t, c.store, source, 0)); len(got) != 0 {
		t.Fatalf("with the model's floor at 0.999: %v", got)
	}
	if got := relatedPaths(related(t, c.store, source, 0.0001)); !reflect.DeepEqual(got, low) {
		t.Fatalf("the setting did not replace the model's floor: %v", got)
	}
}

// related-notes 1.1: at most 60 candidates are examined, so a few files
// that fill them are all that is returned, and equal scores are in chunk id
// order.
func TestRelatedCandidateBoundAndTies(t *testing.T) {
	files := map[string]string{}
	for k, v := range relatedNotes {
		files[k] = v
	}
	section := func(i int) string {
		return fmt.Sprintf("## Part %d\n\nThe price of part %d is billed monthly, and its cost is charged in dollars.\n\n", i, i)
	}
	for _, name := range []string{"big-a.md", "big-b.md"} {
		var b strings.Builder
		b.WriteString("# Big\n\n")
		for i := 0; i < 40; i++ {
			b.WriteString(section(i))
		}
		files[name] = b.String()
	}
	c, _ := relatedCorpus(t, files, "nomic-embed-text")
	source := passageOf(t, c.store, "pricing.md", "Pricing")
	db := rawDB(t, c)
	// Every passage of the two big files has the vector of the cited
	// passage: 80 candidates with the best score there is.
	exec(t, db, `UPDATE vectors SET blob = (SELECT blob FROM vectors WHERE chunk_id = ?1), scale = (SELECT scale FROM vectors WHERE chunk_id = ?1)
		WHERE chunk_id IN (SELECT id FROM chunks WHERE path IN ('big-a.md', 'big-b.md'))`, source.ChunkID)
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM chunks WHERE path IN ('big-a.md', 'big-b.md')`).Scan(&n); err != nil || n < 70 {
		t.Fatalf("fixture: %d passages in the big files, %v", n, err)
	}
	res := related(t, c.store, source, 0)
	got := relatedPaths(res)
	// invoices.md and costs.md qualify too, and are past the 60 candidates.
	if len(got) != 2 || !strings.HasPrefix(got[0], "big-") || !strings.HasPrefix(got[1], "big-") {
		t.Fatalf("related %v", got)
	}
	// Equal scores: the smaller chunk id first, and each file's passage is
	// its first.
	if res.Hits[0].ChunkID >= res.Hits[1].ChunkID {
		t.Fatalf("ties are not in chunk id order: %d %d", res.Hits[0].ChunkID, res.Hits[1].ChunkID)
	}
	for _, h := range res.Hits {
		var first int64
		if err := db.QueryRow(`SELECT min(id) FROM chunks WHERE path = ?`, h.Path).Scan(&first); err != nil || first != h.ChunkID {
			t.Fatalf("%s: passage %d, the file's first is %d (%v)", h.Path, h.ChunkID, first, err)
		}
	}

	// At most six files, however many qualify.
	many := map[string]string{"pricing.md": relatedNotes["pricing.md"]}
	for i := 0; i < 9; i++ {
		many[fmt.Sprintf("n%d.md", i)] = fmt.Sprintf("# Note %d\n\nThe price of plan %d is billed monthly, and its cost is charged in dollars.\n", i, i)
	}
	c, _ = relatedCorpus(t, many, "nomic-embed-text")
	res = related(t, c.store, passageOf(t, c.store, "pricing.md", "Pricing"), 0)
	if len(res.Hits) != RelatedFiles {
		t.Fatalf("%d related files of 9 that qualify", len(res.Hits))
	}
}

// related-notes 1.1: the vectors in the index are the authority. Nothing
// about the configured embedding model is asked, so a lookup runs the same
// whatever the index was embedded with, and a part of the corpus without
// vectors is said.
func TestRelatedUsesTheRecordedModel(t *testing.T) {
	// A model this build has no floor for: the default floor applies.
	c, emb := relatedCorpus(t, relatedNotes, "some-other-embedder")
	calls, _ := emb.Counts()
	source := passageOf(t, c.store, "pricing.md", "Pricing")
	res := related(t, c.store, source, 0)
	if res.Mode != ModeMeaning || len(res.Hits) != 2 {
		t.Fatalf("mode %q, related %v", res.Mode, relatedPaths(res))
	}
	if after, _ := emb.Counts(); after != calls {
		t.Fatal("the lookup asked the embedder")
	}

	// Some passages lost their vectors: the rest are ranked, and it is said.
	db := rawDB(t, c)
	exec(t, db, `DELETE FROM vectors WHERE chunk_id IN (SELECT id FROM chunks WHERE path = 'invoices.md')`)
	res = related(t, c.store, source, 0)
	if res.Mode != ModeMeaning || !reflect.DeepEqual(relatedPaths(res), []string{"costs.md"}) {
		t.Fatalf("partly embedded: mode %q, related %v", res.Mode, relatedPaths(res))
	}
	st, err := c.store.Embedding()
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("Related notes were ranked over the %d of %d passages that have embeddings. Re-index to embed the rest.", st.Vectors, st.Chunks)
	if res.Notice != want || st.Vectors >= st.Chunks {
		t.Fatalf("notice %q, want %q", res.Notice, want)
	}
}

// related-notes 1.1: without a usable stored vector the words of the
// passage are the query, and the result says so.
func TestRelatedKeywordFallback(t *testing.T) {
	keywordNotes := map[string]string{
		"pricing.md": relatedNotes["pricing.md"],
		"tiers.md":   "# Tiers\n\nThe usage tiers have a floor, and every account has a minimum.\n\n## More\n\nAn account is one customer.\n",
		"floor.md":   "# Floor\n\nA floor of twenty dollars is what the smallest of all the plans is sold for.\n",
		"garden.md":  "# Garden\n\nTomatoes like six hours of sun and regular watering through the whole summer.\n",
	}
	check := func(t *testing.T, res Related, notice string) {
		t.Helper()
		got := relatedPaths(res)
		if res.Mode != ModeKeyword || res.Notice != notice {
			t.Fatalf("mode %q, notice %q, want %q", res.Mode, res.Notice, notice)
		}
		if len(got) != 2 || !contains(got, "tiers.md") || !contains(got, "floor.md") {
			t.Fatalf("related %v", got)
		}
	}

	t.Run("an index without embeddings", func(t *testing.T) {
		c, _ := relatedCorpus(t, keywordNotes, "")
		res := related(t, c.store, passageOf(t, c.store, "pricing.md", "Pricing"), 0)
		check(t, res, relatedNoEmbeddings)
		// BM25 order, as a keyword search of the same words gives it.
		want, err := c.store.SearchKeywordFor(context.Background(), 60, func(typ tokenizer.Type) (string, bool) {
			return BuildMatch(res.Source.Text, typ)
		})
		if err != nil {
			t.Fatal(err)
		}
		var order []string
		for _, h := range want {
			if h.Path != "pricing.md" && !contains(order, h.Path) {
				order = append(order, h.Path)
			}
		}
		if !reflect.DeepEqual(relatedPaths(res), order) {
			t.Fatalf("related %v, keyword order %v", relatedPaths(res), order)
		}
		// A floor is for cosines and does not apply to keywords.
		check(t, related(t, c.store, res.Source, 0.999), relatedNoEmbeddings)
	})

	t.Run("the cited passage has no vector", func(t *testing.T) {
		c, emb := relatedCorpus(t, keywordNotes, "nomic-embed-text")
		calls, _ := emb.Counts()
		source := passageOf(t, c.store, "pricing.md", "Pricing")
		exec(t, rawDB(t, c), `DELETE FROM vectors WHERE chunk_id = ?`, source.ChunkID)
		check(t, related(t, c.store, source, 0), relatedNoVector)
		if after, _ := emb.Counts(); after != calls {
			t.Fatal("the fallback asked the embedder")
		}
	})

	t.Run("vector data that cannot be used", func(t *testing.T) {
		for name, damage := range map[string]string{
			"the cited vector is of another size": `UPDATE vectors SET dims = 3, blob = x'010203' WHERE chunk_id = ?1`,
			"the cited vector is not a blob":      `UPDATE vectors SET blob = 'text' WHERE chunk_id = ?1`,
			"the cited vector is all zero":        `UPDATE vectors SET blob = zeroblob(length(blob)), scale = 0 WHERE chunk_id = ?1`,
			"the cited vector has no scale":       `UPDATE vectors SET scale = -1 WHERE chunk_id = ?1`,
			"the recorded size is not a size":     `UPDATE meta SET value = 'many' WHERE key = 'embedding_dims' AND ?1 > 0`,
			"the recorded size is too large":      `UPDATE meta SET value = '99999999' WHERE key = 'embedding_dims' AND ?1 > 0`,
			"the vectors cannot be read":          `ALTER TABLE vectors RENAME COLUMN blob TO gone`,
		} {
			t.Run(name, func(t *testing.T) {
				c, _ := relatedCorpus(t, keywordNotes, "nomic-embed-text")
				source := passageOf(t, c.store, "pricing.md", "Pricing")
				if strings.Contains(damage, "?1") {
					exec(t, rawDB(t, c), damage, source.ChunkID)
				} else {
					exec(t, rawDB(t, c), damage)
				}
				res := related(t, c.store, source, 0)
				if !strings.HasPrefix(res.Notice, "Related notes were matched by keyword: the stored embeddings cannot be used (") ||
					!strings.HasSuffix(res.Notice, ").") || strings.ContainsAny(res.Notice, "\n\x1b") || len(res.Notice) > 300 {
					t.Fatalf("notice %q", res.Notice)
				}
				check(t, res, res.Notice)
				// A notice names no passage.
				if strings.Contains(res.Notice, "twenty dollars") {
					t.Fatalf("the notice quotes the passage: %q", res.Notice)
				}
			})
		}
	})

	t.Run("another vector that cannot be compared is skipped", func(t *testing.T) {
		c, _ := relatedCorpus(t, keywordNotes, "nomic-embed-text")
		source := passageOf(t, c.store, "pricing.md", "Pricing")
		// Another row that is not a blob is skipped by the scan, not a
		// failure: the ranking runs on the rest.
		exec(t, rawDB(t, c), `UPDATE vectors SET blob = 'text' WHERE chunk_id = (SELECT id FROM chunks WHERE path = 'garden.md')`)
		if res := related(t, c.store, source, 0); res.Mode != ModeMeaning {
			t.Fatalf("mode %q, notice %q", res.Mode, res.Notice)
		}
	})
}

// related-notes 1.1: a passage with no word the recorded tokenizer can
// search has no related note, and that is said.
func TestRelatedNoSearchableKeyword(t *testing.T) {
	c := newCorpus(t, map[string]string{
		"short.md": "# ab\n\nab cd ef gh ij kl mn op qr st uv wx yz ab cd ef gh ij kl mn op qr st uv wx yz ab cd ef gh ij kl mn.\n",
		"other.md": "# Other\n\nab cd ef and some longer words that a trigram index can match, such as lighthouse.\n",
	})
	c.ix.Settings.Tokenizer = tokenizer.Trigram
	c.index(t)
	source, err := c.store.Passage(context.Background(), index.PassageLocator{Path: "short.md", Kind: ptrTo("markdown")})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := BuildMatch(passageQuery(source.Text), tokenizer.Trigram); ok {
		t.Fatalf("fixture: the passage has a searchable word: %q", source.Text)
	}
	res := related(t, c.store, source, 0)
	if res.Mode != ModeKeyword || len(res.Hits) != 0 || res.Notice != "No related note was looked for. The cited passage has no searchable word, and meaning could not rank: the index holds no embeddings." {
		t.Fatalf("mode %q, related %v, notice %q", res.Mode, relatedPaths(res), res.Notice)
	}
}

func ptrTo[T any](v T) *T { return &v }

// related-notes 1.1: the fallback query is built for the tokenizer the index
// records, not for the one the configuration asks for.
func TestRelatedKeywordUsesTheRecordedTokenizer(t *testing.T) {
	files := map[string]string{
		// "pembayarannya" holds "bayar" as a substring and as no word.
		"sumber.md": "# Sumber\n\nbayar\n",
		"lain.md":   "# Lain\n\nSemua pembayarannya dicatat oleh bagian keuangan setiap akhir bulan berjalan.\n",
		"kata.md":   "# Kata\n\nKami bayar tagihan listrik dan air pada tanggal lima setiap bulan berjalan.\n",
	}
	paths := func(typ tokenizer.Type) []string {
		t.Helper()
		c := newCorpus(t, files)
		c.ix.Settings.Tokenizer = typ
		c.ix.Settings.MinFileLetters = 1
		c.index(t)
		// The configuration asks for another tokenizer now; the table is
		// what it was built as.
		c.ix.Settings.Tokenizer = tokenizer.English
		source, err := c.store.Passage(context.Background(), index.PassageLocator{Path: "sumber.md", Kind: ptrTo("markdown")})
		if err != nil {
			t.Fatal(err)
		}
		got := relatedPaths(related(t, c.store, source, 0))
		return got
	}
	// A trigram index matches the substring too; a unicode index the word.
	if got := paths(tokenizer.Trigram); len(got) != 2 || !contains(got, "lain.md") || !contains(got, "kata.md") {
		t.Fatalf("trigram: %v", got)
	}
	if got := paths(tokenizer.Unicode); !reflect.DeepEqual(got, []string{"kata.md"}) {
		t.Fatalf("unicode: %v", got)
	}

	// A recorded tokenizer this build does not know is an error, not a
	// search with other rules.
	c := newCorpus(t, files)
	c.ix.Settings.MinFileLetters = 1
	c.index(t)
	source, err := c.store.Passage(context.Background(), index.PassageLocator{Path: "sumber.md", Kind: ptrTo("markdown")})
	if err != nil {
		t.Fatal(err)
	}
	exec(t, rawDB(t, c), `INSERT INTO meta(key, value) VALUES ('search_tokenizer', 'klingon')
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`)
	var terr *index.TokenizerError
	if _, err := FindRelated(context.Background(), c.store, source, 0); !errors.As(err, &terr) {
		t.Fatalf("an unknown tokenizer: %v", err)
	}
}

// A double quote in a passage is prose: the words inside it are terms, not
// one phrase that only the passage itself would match.
func TestRelatedPassageQuotesAreNotPhrases(t *testing.T) {
	c, _ := relatedCorpus(t, map[string]string{
		"said.md":  "# Said\n\nShe said \"the lighthouse keeper retires in the spring of next year\" and left the harbour.\n",
		"other.md": "# Other\n\nThe keeper of the old lighthouse was seen again in the village this morning.\n",
	}, "")
	res := related(t, c.store, passageOf(t, c.store, "said.md", "Said"), 0)
	if !reflect.DeepEqual(relatedPaths(res), []string{"other.md"}) {
		t.Fatalf("related %v", relatedPaths(res))
	}
}

// related-notes 1.1: an ended context is an interruption, in either mode,
// and a lookup needs a passage.
func TestRelatedEndedContext(t *testing.T) {
	for _, model := range []string{"", "nomic-embed-text"} {
		c, _ := relatedCorpus(t, relatedNotes, model)
		source := passageOf(t, c.store, "pricing.md", "Pricing")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if res, err := FindRelated(ctx, c.store, source, 0); !errors.Is(err, context.Canceled) || len(res.Hits) != 0 {
			t.Fatalf("model %q: %v %v", model, relatedPaths(res), err)
		}
		if _, err := FindRelated(context.Background(), c.store, index.Hit{}, 0); err == nil {
			t.Fatal("a lookup without a passage ran")
		}
		if _, err := FindRelated(context.Background(), nil, source, 0); err == nil {
			t.Fatal("a lookup without an index ran")
		}
	}
}

// related-notes 1.1: the lookup reads. Through an index opened read-only it
// changes no file, in either mode, and gives what the writable index gives.
func TestRelatedReadsOnly(t *testing.T) {
	for _, model := range []string{"", "nomic-embed-text"} {
		c, _ := relatedCorpus(t, relatedNotes, model)
		source := passageOf(t, c.store, "pricing.md", "Pricing")
		want := related(t, c.store, source, 0)
		if len(want.Hits) == 0 {
			t.Fatalf("fixture: model %q finds nothing", model)
		}
		file := c.store.Path()
		if err := c.store.CheckpointForTest(); err != nil {
			t.Fatal(err)
		}
		c.store.Close()
		before := listing(t, filepath.Dir(file))
		ro, err := index.OpenReadOnly(file)
		if err != nil {
			t.Fatal(err)
		}
		src, err := ro.Passage(context.Background(), index.PassageLocator{Path: "pricing.md", Heading: ptrTo("Pricing")})
		if err != nil {
			t.Fatal(err)
		}
		got := related(t, ro, src, 0)
		ro.Close()
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("model %q: read-only %v %q, writable %v %q", model, relatedPaths(got), got.Mode, relatedPaths(want), want.Mode)
		}
		if after := listing(t, filepath.Dir(file)); !reflect.DeepEqual(after, before) {
			t.Fatalf("model %q: the lookup changed the index directory:\nbefore %v\nafter  %v", model, before, after)
		}
	}
}

// listing is every file of a directory with its size and modification time.
func listing(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = fmt.Sprintf("%d %s", info.Size(), info.ModTime().UTC().Format("15:04:05.000000000"))
	}
	return out
}
