package index

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"idxr/internal/chunk"
	"idxr/internal/extract/doctest"
	"idxr/internal/settings"
)

// words is a text of n distinct tokens.
func words(prefix string, n int) string {
	w := make([]string, n)
	for i := range w {
		w[i] = fmt.Sprintf("%s%d", prefix, i)
	}
	return strings.Join(w, " ")
}

func mustSketch(t *testing.T, text string) Sketch {
	t.Helper()
	sk, ok := SketchText(text)
	if !ok {
		t.Fatalf("no sketch for a text of %d tokens", sk.Tokens)
	}
	return sk
}

// prose is one made-up document as a single text.
func prose(seed uint64) string { return strings.Join(doctest.Prose(seed, 8, 60), "\n\n") }

// 1.1: case, punctuation, white space, and compatibility forms do not change
// the sketch; letters and digits do.
func TestSketchNormalization(t *testing.T) {
	base := prose(1)
	sk := mustSketch(t, base)
	variants := map[string]string{
		"upper case":  strings.ToUpper(base),
		"punctuation": strings.NewReplacer(" ", ", ", ".", "!?").Replace(base),
		"white space": strings.Join(strings.Fields(base), "\n\t  "),
		"markup":      "# " + strings.ReplaceAll(base, "\n\n", "\n\n* **") + " _",
	}
	for name, v := range variants {
		if got := mustSketch(t, v); got != sk {
			t.Errorf("%s changed the sketch: %d matches", name, got.Matches(&sk))
		}
	}
	// NFKC: a ligature, full-width digits, and a decomposed accent are the
	// characters they stand for.
	tail := " " + words("w", MinSketchTokens)
	pairs := [][2]string{
		{"the ﬁle", "the file"},
		{"room １２", "room 12"},
		{"café menu", "café menu"},
		{"ÉCOLE", "école"},
	}
	for _, p := range pairs {
		a, b := mustSketch(t, p[0]+tail), mustSketch(t, p[1]+tail)
		if a != b {
			t.Errorf("%q and %q differ", p[0], p[1])
		}
	}
	// A different word is a different token.
	a, b := mustSketch(t, "alpha beta gamma delta epsilon"+tail), mustSketch(t, "alpha beta gamma delta zeta"+tail)
	if a == b {
		t.Error("a changed word did not change the sketch")
	}
	// Letters of any script and digits are tokens; symbols are not.
	var s Sketcher
	s.Write("Привет 世界 x42 — ★ ٣٤ กิน")
	// Привет, 世, 界, x42, ٣٤, and the two Thai letters, the first with the
	// vowel mark written on it.
	if got, _ := s.Sketch(); got.Tokens != 7 {
		t.Errorf("tokens = %d", got.Tokens)
	}
}

// 1.1: an unspaced letter is its own token, so a following spaced letter or
// digit starts a new token with or without white space between them. Digits
// of an unspaced script are one run of digits, not one token each.
func TestSketchMixedScriptBoundaries(t *testing.T) {
	tail := " " + words("w", MinSketchTokens)
	for _, p := range [][2]string{
		{"世abc" + tail, "世 abc" + tail},
		{"使用SQL" + tail, "使用 SQL" + tail},
		{"第1章" + tail, "第 1 章" + tail},
	} {
		a, b := mustSketch(t, p[0]), mustSketch(t, p[1])
		if a != b {
			t.Errorf("%q and %q differ: %d matches, %d and %d tokens", p[0], p[1], a.Matches(&b), a.Tokens, b.Tokens)
		}
	}
	var s Sketcher
	s.Write("๑๒๓")
	if got, _ := s.Sketch(); got.Tokens != 1 {
		t.Fatalf("three Thai digits made %d tokens, want 1", got.Tokens)
	}
}

// 1.1: a token continues across Write calls and stops at Break or any
// separator; a shingle runs across both.
func TestSketchShingleBoundaries(t *testing.T) {
	text := words("t", 150)
	whole := mustSketch(t, text)

	var pieces Sketcher
	for i := 0; i < len(text); i += 7 {
		pieces.Write(text[i:min(i+7, len(text))])
	}
	if got, ok := pieces.Sketch(); !ok || got != whole {
		t.Fatal("text written in pieces has another sketch")
	}

	// A Break where the text had a space changes nothing.
	var broken Sketcher
	for i, w := range strings.Fields(text) {
		if i > 0 {
			broken.Break()
		}
		broken.Write(w)
	}
	if got, _ := broken.Sketch(); got != whole {
		t.Fatal("breaks between the words changed the sketch")
	}

	// A Break inside a word splits it.
	var split Sketcher
	split.Write("t0 t1 t")
	split.Break()
	split.Write("2" + text[len("t0 t1 t2"):])
	if got, _ := split.Sketch(); got.Tokens != whole.Tokens+1 || got == whole {
		t.Fatalf("split word: %d tokens", got.Tokens)
	}

	// The shingle is five tokens: texts that share every run of four
	// tokens and no run of five have nothing in common.
	if ShingleTokens != 5 {
		t.Fatal("shingle size")
	}
	shared := "a b c d"
	var x, y strings.Builder
	for i := range 60 {
		fmt.Fprintf(&x, "%s x%d ", shared, i)
		fmt.Fprintf(&y, "%s y%d ", shared, i)
	}
	sx, sy := mustSketch(t, x.String()), mustSketch(t, y.String())
	if m := sx.Matches(&sy); m > 2 {
		t.Fatalf("texts without a common shingle match on %d hashes", m)
	}
}

// 1.1: a file of fewer than MinSketchTokens tokens has no sketch.
func TestSketchShortFileRefused(t *testing.T) {
	if MinSketchTokens != 100 || SketchHashes != 128 || DuplicateMatches != 103 {
		t.Fatal("the fixed constants moved")
	}
	if sk, ok := SketchText(words("w", MinSketchTokens-1)); ok || sk.Tokens != MinSketchTokens-1 {
		t.Fatalf("a short text was sketched: %v %d", ok, sk.Tokens)
	}
	if _, ok := SketchText(words("w", MinSketchTokens)); !ok {
		t.Fatal("a text of the minimum was not sketched")
	}
	// A letter of a script written without spaces is a token and half a
	// word: 199 of them are short, 200 are not, and a short note of them is
	// never sketched however many letters make its hundred tokens.
	han := func(n int) string {
		var b strings.Builder
		for i := range n {
			b.WriteRune(rune(0x4E00 + i))
		}
		return b.String()
	}
	if sk, ok := SketchText(han(2*MinSketchTokens - 1)); ok || sk.Tokens != 2*MinSketchTokens-1 {
		t.Fatalf("a short Han note was sketched: %v %d", ok, sk.Tokens)
	}
	if _, ok := SketchText(han(2 * MinSketchTokens)); !ok {
		t.Fatal("a Han text of the minimum was not sketched")
	}
	if _, ok := SketchText(han(2*MinSketchTokens-2) + " word"); !ok {
		t.Fatal("halves and words do not add up")
	}
	// Punctuation is not a token, however much of it there is.
	if _, ok := SketchText(strings.Repeat("— ... !!! ", 500) + words("w", 20)); ok {
		t.Fatal("punctuation counted as tokens")
	}
	if _, ok := SketchText(""); ok {
		t.Fatal("an empty text was sketched")
	}
	var empty Sketcher
	if _, ok := empty.Sketch(); ok {
		t.Fatal("nothing written was sketched")
	}
}

// 1.1: the sketch of a text is the same on every run and every build. The
// pinned values change only with the hash rules, which must then raise
// sketchVersion so stored sketches of the old rules are not compared.
func TestSketchDeterministic(t *testing.T) {
	a, b := mustSketch(t, prose(7)), mustSketch(t, prose(7))
	if a != b {
		t.Fatal("two sketches of one text differ")
	}
	sk := mustSketch(t, words("w", 200))
	got := fmt.Sprintf("%016x %016x %016x", sk.Mins[0], sk.Mins[64], sk.Mins[127])
	const want = "037feb93f89fcf47 010e2ca139401ede 000c3739205780b1"
	if got != want {
		t.Fatalf("the hash rules changed: %s (raise sketchVersion and update the pin)", got)
	}
	if sketchVersion != 1 {
		t.Fatal("sketchVersion moved: update the pin")
	}
}

// 1.1: the estimate follows the Jaccard similarity of the shingle sets.
func TestSketchSimilarity(t *testing.T) {
	doc := strings.Fields(prose(3))
	sk := mustSketch(t, strings.Join(doc, " "))
	if s := sk.Similarity(&sk); s != 1 || !sk.NearIdentical(&sk) {
		t.Fatalf("self similarity %v", s)
	}
	other := mustSketch(t, prose(4))
	if s := sk.Similarity(&other); s > 0.1 || sk.NearIdentical(&other) {
		t.Fatalf("unrelated texts: %v", s)
	}
	// One word in a hundred changed: about 5% of the shingles differ, and
	// the files are near-identical.
	edited := append([]string(nil), doc...)
	for i := 50; i < len(edited); i += 100 {
		edited[i] = "changed"
	}
	ed := mustSketch(t, strings.Join(edited, " "))
	if s := sk.Similarity(&ed); s < 0.8 || !sk.NearIdentical(&ed) {
		t.Fatalf("a light edit: %v", s)
	}
	// Half of the text shared and half not: well below the threshold.
	half := append(append([]string(nil), doc[:len(doc)/2]...), strings.Fields(prose(5))[:len(doc)/2]...)
	h := mustSketch(t, strings.Join(half, " "))
	if s := sk.Similarity(&h); s > 0.5 || sk.NearIdentical(&h) {
		t.Fatalf("half shared: %v", s)
	}
	// The boundary is DuplicateMatches equal minimums.
	var a, b Sketch
	for i := range b.Mins {
		b.Mins[i] = uint64(i)
		a.Mins[i] = uint64(i)
		if i >= DuplicateMatches {
			a.Mins[i] = ^uint64(0)
		}
	}
	if !a.NearIdentical(&b) {
		t.Fatal("103 of 128 is near-identical")
	}
	a.Mins[0] = ^uint64(0)
	if a.NearIdentical(&b) {
		t.Fatal("102 of 128 is not near-identical")
	}
}

// 1.1: the estimate is unbiased and as close as 128 hashes allow. Sets of
// known Jaccard similarity are built from distinct tokens: two texts of
// shared+own tokens each, all distinct, share shared/(shared+2*own) of
// their shingles, less the few shingles across the joins.
func TestSketchEstimateAccuracy(t *testing.T) {
	for _, want := range []float64{0.5, 0.8, 0.9} {
		var sum, sumSq float64
		const trials = 60
		for trial := range trials {
			const total = 1200
			shared := int(float64(total) * 2 * want / (1 + want))
			own := total - shared
			prefix := fmt.Sprintf("s%d_%v_", trial, want)
			common := words(prefix+"c", shared)
			a := mustSketch(t, common+" "+words(prefix+"a", own))
			b := mustSketch(t, common+" "+words(prefix+"b", own))
			s := a.Similarity(&b)
			sum += s
			sumSq += s * s
		}
		mean := sum / trials
		sd := math.Sqrt(sumSq/trials - mean*mean)
		// The binomial deviation of one estimate is sqrt(J(1-J)/128): 0.044
		// at 0.5. The mean of 60 is within a fifth of that of J.
		if math.Abs(mean-want) > 0.02 || sd > 1.5*math.Sqrt(want*(1-want)/SketchHashes) {
			t.Errorf("J %.2f: mean %.3f, deviation %.3f", want, mean, sd)
		}
	}
}

// 1.1: passages are joined into the file's text once: the overlap between
// adjacent passages is not written twice, so the sketch does not depend on
// where the passages were cut.
func TestSketchChunksJoinsOverlap(t *testing.T) {
	pages := doctest.Prose(11, 6, 400)
	whole := mustSketch(t, strings.Join(pages, "\n"))
	for _, cut := range []struct{ max, overlap int }{{1500, 200}, {600, 150}, {300, 0}, {5000, 1000}} {
		s := settings.Default()
		s.ChunkMaxChars, s.ChunkOverlap = cut.max, cut.overlap
		chunks, empty := chunk.PDF(pages, s)
		if len(empty) != 0 || len(chunks) < len(pages) {
			t.Fatalf("fixture: %d chunks", len(chunks))
		}
		got, ok := sketchChunks(chunks)
		if !ok || got != whole {
			t.Errorf("cut %+v: %d of %d matches, %d tokens and %d", cut, got.Matches(&whole), SketchHashes, got.Tokens, whole.Tokens)
		}
	}
	// A passage whose text does not fill its range is written whole and does
	// not panic; neither does a range that ends before it starts. Even an
	// adjacent non-filling passage starts a new token.
	odd := []chunk.Chunk{
		{Text: words("a", 80), CharStart: 0, CharEnd: 10},
		{Text: words("b", 80), CharStart: 5, CharEnd: 3},
		{Text: words("c", 80), CharStart: 2, CharEnd: 2},
	}
	if sk, ok := sketchChunks(odd); !ok || sk.Tokens != 240 {
		t.Fatalf("odd ranges: %v %d", ok, sk.Tokens)
	}
	short := []chunk.Chunk{
		{Text: "abc", CharStart: 0, CharEnd: 3},
		{Text: "d", CharStart: 3, CharEnd: 5},
	}
	if sk, _ := sketchChunks(short); sk.Tokens != 2 {
		t.Fatalf("an adjacent non-filling passage made %d tokens, want 2", sk.Tokens)
	}
}

// 1.1: normalization runs across passage boundaries, so a base character and
// its combining mark split between two passages still compose as they do in
// the whole text.
func TestSketchChunksNormalizeAcrossBoundary(t *testing.T) {
	full := "cafe\u0301 " + words("w", 120)
	runes := []rune(full)
	cut := len([]rune("cafe"))
	chunks := []chunk.Chunk{
		{Text: string(runes[:cut]), CharStart: 0, CharEnd: cut},
		{Text: string(runes[cut:]), CharStart: cut, CharEnd: len(runes)},
	}
	got, ok := sketchChunks(chunks)
	want := mustSketch(t, full)
	if !ok || got != want {
		t.Fatalf("split normalization: %v, %d of %d matches, %d and %d tokens",
			ok, got.Matches(&want), SketchHashes, got.Tokens, want.Tokens)
	}
}

// 1.1: one document as Markdown, text, DOCX, and EPUB indexes to
// near-identical sketches, and a different document does not.
func TestFingerprintSameDocumentInFormats(t *testing.T) {
	dir := t.TempDir()
	paras := doctest.Prose(21, 10, 80)
	var md strings.Builder
	for i, p := range paras {
		if i%3 == 0 {
			fmt.Fprintf(&md, "## Part %d\n\n", i/3+1)
		}
		md.WriteString(p + "\n\n")
	}
	write(t, dir, "doc.md", md.String())
	write(t, dir, "doc.txt", strings.Join(paras, "\n\n"))
	writeBytes(t, dir, "doc.docx", doctest.Paragraphs(paras...))
	var chapters []doctest.Chapter
	for i := 0; i < len(paras); i += 4 {
		var body strings.Builder
		for _, p := range paras[i:min(i+4, len(paras))] {
			body.WriteString("<p>" + p + "</p>")
		}
		chapters = append(chapters, doctest.Chapter{Name: fmt.Sprintf("c%d.xhtml", i), Body: body.String()})
	}
	writeBytes(t, dir, "doc.epub", doctest.EPUB(chapters...))
	write(t, dir, "other.md", strings.Join(doctest.Prose(22, 10, 80), "\n\n"))
	write(t, dir, "short.md", "A short note.")

	ix := newIndexer(t, dir)
	mustRun(t, ix)
	got, err := ix.Store.FileSketches(context.Background(), []string{"doc.md", "doc.txt", "doc.docx", "doc.epub", "other.md", "short.md"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got["short.md"]; ok || len(got) != 5 {
		t.Fatalf("sketches for %d files", len(got))
	}
	copies := []string{"doc.md", "doc.txt", "doc.docx", "doc.epub"}
	for i, a := range copies {
		for _, b := range copies[i+1:] {
			x, y := got[a], got[b]
			if !x.NearIdentical(&y) {
				t.Errorf("%s and %s: %v", a, b, x.Similarity(&y))
			}
		}
		x, o := got[a], got["other.md"]
		if x.Similarity(&o) > 0.1 {
			t.Errorf("%s and other.md: %v", a, x.Similarity(&o))
		}
	}
}

// storedSketches is every row of the sketch table, by path, as stored.
func storedSketches(t *testing.T, s *Store) map[string]string {
	t.Helper()
	rows, err := s.db.Query(`SELECT f.path, fp.version, fp.tokens, hex(fp.sketch) FROM file_fingerprints fp JOIN files f ON f.id = fp.file_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var path, hex string
		var version, tokens int
		if err := rows.Scan(&path, &version, &tokens, &hex); err != nil {
			t.Fatal(err)
		}
		out[path] = fmt.Sprintf("%d/%d/%s", version, tokens, hex)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func sketchRowCount(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM file_fingerprints`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// 1.2: a run writes a sketch with each file, replaces it with the file, and
// removes it with the file; a change of chunk settings starts over.
func TestFingerprintWrittenWithFile(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.md", prose(31))
	write(t, dir, "b.md", prose(32))
	write(t, dir, "short.md", "Too short to sketch.")
	ix := newIndexer(t, dir)
	mustRun(t, ix)
	first := storedSketches(t, ix.Store)
	if len(first) != 2 || first["a.md"] == "" || first["b.md"] == "" {
		t.Fatalf("sketches: %v", first)
	}

	// Rewritten: a new sketch, of the new text.
	write(t, dir, "a.md", prose(33))
	mustRun(t, ix)
	second := storedSketches(t, ix.Store)
	if len(second) != 2 || second["a.md"] == first["a.md"] || second["b.md"] != first["b.md"] {
		t.Fatal("the rewritten file kept its old sketch, or another file changed")
	}
	want := mustSketch(t, prose(33))
	got, err := ix.Store.FileSketches(context.Background(), []string{"a.md"})
	if err != nil {
		t.Fatal(err)
	}
	if g := got["a.md"]; !g.NearIdentical(&want) {
		t.Fatalf("the new sketch is not of the new text: %v", g.Similarity(&want))
	}

	// Shortened below the minimum: the sketch goes.
	write(t, dir, "a.md", "Now a short note.")
	mustRun(t, ix)
	if rows := storedSketches(t, ix.Store); len(rows) != 1 || rows["b.md"] == "" {
		t.Fatalf("after shortening: %v", rows)
	}

	// Deleted: the sketch goes with the file row.
	if err := os.Remove(filepath.Join(dir, "b.md")); err != nil {
		t.Fatal(err)
	}
	mustRun(t, ix)
	if n := sketchRowCount(t, ix.Store); n != 0 {
		t.Fatalf("%d sketches after the delete", n)
	}

	// A change of chunk settings rewrites every file, sketches included.
	write(t, dir, "b.md", prose(32))
	mustRun(t, ix)
	ix.Settings.ChunkMaxChars = 700
	sum := mustRun(t, ix)
	if sum.Rebuilt == "" || sketchRowCount(t, ix.Store) != 1 {
		t.Fatalf("after a settings change: %+v, %d sketches", sum, sketchRowCount(t, ix.Store))
	}
	if rows := storedSketches(t, ix.Store); rows["b.md"] != second["b.md"] {
		t.Fatal("the sketch depends on where the passages were cut")
	}
}

// 1.2: the step to version 6 fills the sketches from the stored passages,
// exactly as an indexing run writes them, and touches nothing else.
func TestFingerprintMigrationFromVersion5(t *testing.T) {
	dir := copyFixtures(t)
	write(t, dir, "long.md", prose(41))
	write(t, dir, "copy.txt", prose(41))
	ix := newIndexer(t, dir)
	mustRun(t, ix)
	file := ix.Store.Path()
	want := storedSketches(t, ix.Store)
	if want["long.md"] == "" || want["copy.txt"] == "" {
		t.Fatalf("fixture: %v", want)
	}
	before, vectors, passages := countRows(t, ix.Store), vectorSum(t, ix.Store), passageSum(t, ix.Store)
	makeVersion5(t, ix.Store)
	ix.Store.Close()

	// A run that may not write sees one step to take, and changes nothing.
	sum := fileSum(t, file)
	var schema *SchemaError
	if _, err := OpenReadOnly(file); !errors.As(err, &schema) || schema.Plan == nil || schema.Plan.Destructive ||
		len(schema.Plan.Steps) != 1 || schema.Plan.From != 5 || schema.Plan.To != 6 {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	if fileSum(t, file) != sum {
		t.Fatal("a refused open changed the index")
	}

	// An interrupted upgrade leaves version 5.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := OpenUpgrade(ctx, file); err == nil {
		t.Fatal("a cancelled upgrade succeeded")
	}
	if _, version := countsOf(t, file); version != "5" {
		t.Fatalf("version %q after a failed upgrade", version)
	}

	s, rebuilt, err := OpenUpgrade(context.Background(), file)
	if err != nil || rebuilt != "" {
		t.Fatalf("upgrade: %q %v", rebuilt, err)
	}
	defer s.Close()
	if v, _ := s.Meta(MetaSchemaVersion); v != "6" {
		t.Fatalf("version %q", v)
	}
	if got := storedSketches(t, s); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("migrated sketches differ from indexed ones:\n%v\n%v", got, want)
	}
	if countRows(t, s) != before || vectorSum(t, s) != vectors || passageSum(t, s) != passages {
		t.Fatal("the step changed a passage or a vector")
	}
	if err := s.integrity(); err != nil {
		t.Fatal(err)
	}
}

// 1.3: FileSketches returns the usable sketches it is asked for, leaves out
// the rest without failing, and works read-only.
func TestFingerprintRead(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.md", prose(51))
	write(t, dir, "b.md", prose(52))
	write(t, dir, "bad-version.md", prose(53))
	write(t, dir, "bad-size.md", prose(54))
	write(t, dir, "bad-type.md", prose(55))
	write(t, dir, "short.md", "Short.")
	ix := newIndexer(t, dir)
	mustRun(t, ix)
	for _, q := range []string{
		`UPDATE file_fingerprints SET version = 99 WHERE file_id = (SELECT id FROM files WHERE path = 'bad-version.md')`,
		`UPDATE file_fingerprints SET sketch = X'00' WHERE file_id = (SELECT id FROM files WHERE path = 'bad-size.md')`,
		`UPDATE file_fingerprints SET tokens = 'many' WHERE file_id = (SELECT id FROM files WHERE path = 'bad-type.md')`,
	} {
		if _, err := ix.Store.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	ask := []string{"a.md", "b.md", "a.md", "short.md", "missing.md", "bad-version.md", "bad-size.md", "bad-type.md", "a.md' OR 1=1 --"}
	got, err := ix.Store.FileSketches(ctx, ask)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d sketches: %v", len(got), keys(got))
	}
	a, b := got["a.md"], got["b.md"]
	if wa := mustSketch(t, prose(51)); !a.NearIdentical(&wa) || a.NearIdentical(&b) {
		t.Fatal("wrong sketches")
	}
	if empty, err := ix.Store.FileSketches(ctx, nil); err != nil || len(empty) != 0 {
		t.Fatalf("no paths: %v %v", empty, err)
	}

	// More paths than one statement takes.
	many := make([]string, 0, 3*maxSketchPaths)
	for i := range 3 * maxSketchPaths {
		many = append(many, fmt.Sprintf("nothing-%d.md", i))
	}
	many = append(many, "b.md")
	if got, err := ix.Store.FileSketches(ctx, many); err != nil || len(got) != 1 {
		t.Fatalf("many paths: %d %v", len(got), err)
	}

	// A cancelled read is an error, not an empty answer.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := ix.Store.FileSketches(cctx, ask); err == nil {
		t.Fatal("a cancelled read succeeded")
	}

	// Read-only.
	if err := ix.Store.CheckpointForTest(); err != nil {
		t.Fatal(err)
	}
	file := ix.Store.Path()
	ix.Store.Close()
	sum := fileSum(t, file)
	ro, err := OpenReadOnly(file)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if got, err := ro.FileSketches(ctx, ask); err != nil || len(got) != 2 {
		t.Fatalf("read-only: %d %v", len(got), err)
	}
	if fileSum(t, file) != sum {
		t.Fatal("a read-only read changed the index")
	}
}

func keys(m map[string]Sketch) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
