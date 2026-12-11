package main

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/conversation"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

// --- conversation-aware-retrieval 6: the two-turn dialogue over a fixture ---
//
// The fixture is the reported case made small. An organisation page has five
// passages; its officers are a table whose rows say "Ketua" and "Sekretaris",
// never "chairman" or "secretary", in a section that does not name the
// organisation, in a file whose name does not either, so no word of the
// questions finds it. A second page is a distractor. The fake
// embedder gives the passages the cosines that were measured on the real
// page for "who is the chairman? what is ikagai?": 0.5536 for the opening,
// 0.5196 for the second passage, and 0.4739 for the table.

const orgPage = `# Profil organisasi

IKAGAI adalah Ikatan Keluarga Alumni Geologi Indonesia, wadah bagi para lulusan untuk saling berbagi kabar dan pengalaman kerja.

## Sejarah

IKAGAI berdiri pada tahun 1975. Sejak itu IKAGAI tumbuh, dan IKAGAI kini memiliki cabang di dua belas kota. Anggota IKAGAI bertemu setiap tahun.

## Kegiatan

Kegiatan IKAGAI meliputi seminar, kunjungan lapangan, dan beasiswa bagi mahasiswa tingkat akhir.

## Keanggotaan

Setiap lulusan dapat mendaftar dengan mengisi formulir dan membayar iuran tahunan kepada bendahara cabang.

## Pengurus

| Jabatan | Nama |
| --- | --- |
| Ketua | Budi Santoso |
| Sekretaris | Sri Wahyuni |
| Bendahara | Agus Salim |

Masa bakti pengurus berlangsung tiga tahun dan dapat diperpanjang satu kali.
`

const clubPage = "# Klub Catur\n\nKlub catur kampus bertemu setiap Kamis malam di aula. Pelatih klub adalah seorang master nasional yang datang sebulan sekali.\n"

// The passages of the fixture, by a word only that passage holds, and the
// dimension its vector points along.
var orgPassages = []struct {
	marker string
	axis   int
}{
	{"Ikatan Keluarga", 0}, // the opening, lines 1-3
	{"seminar", 1},         // Kegiatan
	{"Jabatan", 2},         // Pengurus: the table
	{"catur", 3},           // the distractor page
	{"berdiri", 4},         // Sejarah
	{"formulir", 5},        // Keanggotaan
	{"Tomatoes", 6},        // the desk's garden note
	{"usage tiers", 7},     // the desk's pricing note
}

const orgDims = 12

// orgQueries are the cosines of each question to the passages, in the order
// of orgPassages. The first rule whose word the text holds applies.
var orgQueries = []struct {
	word string
	cos  []float64
}{
	// "and the secretary? who is the chairman? what is ikagai?"
	{"secretary", []float64{0.50, 0.45, 0.52, 0.30, 0.10, 0.10}},
	// "who is the chairman? what is ikagai?", as measured, and the question
	// on its own.
	{"chairman", []float64{0.5536, 0.5196, 0.4739, 0.33, 0.10, 0.10}},
	// "what is ikagai?"
	{"ikagai?", []float64{0.62, 0.45, 0.20, 0.10, 0.10, 0.10}},
}

// orgVectors is the fake embedder of the fixture.
func orgVectors(text string) []float32 {
	v := make([]float32, orgDims)
	for _, q := range orgQueries {
		if !strings.Contains(text, q.word) {
			continue
		}
		rest := 1.0
		for i, c := range q.cos {
			v[i] = float32(c)
			rest -= c * c
		}
		v[orgDims-2] = float32(math.Sqrt(rest))
		return v
	}
	for _, p := range orgPassages {
		if strings.Contains(text, p.marker) {
			v[p.axis] = 1
			return v
		}
	}
	v[orgDims-1] = 1 // any other text: a direction no passage has
	return v
}

var (
	promptSource  = regexp.MustCompile(`(?s)<source number="([0-9]+)"[^>]*>\n(.*?)\n</source>`)
	promptPassage = regexp.MustCompile(`(?s)<passage number="([0-9]+)"[^>]*>\n(.*?)\n</passage>`)
)

// orgChat is the fake chat of the fixture. Asked to order passages, it puts
// the officers' table first when promote is set and keeps the order
// otherwise. Asked a question, it answers from the table when the table is a
// source, citing it, and says the notes name no one when it is not.
func orgChat(promote bool) func([]llmtest.ChatMessage) []string {
	return func(messages []llmtest.ChatMessage) []string {
		last := messages[len(messages)-1].Content
		if messages[0].Content == llm.RerankPrompt {
			var first, rest []string
			for _, m := range promptPassage.FindAllStringSubmatch(last, -1) {
				if promote && strings.Contains(m[2], "Ketua") {
					first = append(first, m[1])
				} else {
					rest = append(rest, m[1])
				}
			}
			return []string{"[" + strings.Join(append(first, rest...), ",") + "]"}
		}
		question := last[strings.LastIndex(last, "Question:"):]
		for _, m := range promptSource.FindAllStringSubmatch(last, -1) {
			switch {
			case !strings.Contains(m[2], "Ketua"):
			case strings.Contains(question, "secretary"):
				return []string{"The secretary is Sri Wahyuni [" + m[1] + "].\n"}
			case strings.Contains(question, "chairman"):
				return []string{"The chairman is Budi Santoso [" + m[1] + "].\n"}
			}
		}
		if strings.Contains(question, "chairman") || strings.Contains(question, "secretary") {
			return []string{"The notes do not name one.\n"}
		}
		return []string{"IKAGAI is an alumni association [1].\n"}
	}
}

// orgDesk is a desk with the fixture indexed by a qwen3 embedding model of
// the local service, a chat model, and a stored conversation whose one
// exchange is the first question.
func orgDesk(t *testing.T, rerank string) (*desk, *llmtest.Server, string) {
	t.Helper()
	d := newDesk(t)
	d.write(d.notes, "organisasi.md", orgPage)
	d.write(d.notes, "klub.md", clubPage)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("qwen3-embedding:8b"),
		llmtest.EmbedModel("nomic-embed-text:latest"))
	t.Cleanup(srv.Close)
	srv.Vectors = orgVectors
	srv.Answer = orgChat(true)
	d.configure(func(c *config.Config) {
		localChat(srv)(c)
		c.Search.Mode, c.Search.EmbeddingModel, c.Search.Rerank = config.SearchHybrid, "qwen3-embedding:8b", rerank
	})
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	s := d.store()
	id := d.seed(s, d.notes, "default", sessionStart, conversation.Exchange{
		Question: "what is ikagai?", Answer: "IKAGAI is an alumni association [1].", Body: conversation.Prose,
		Model: "qwen-test", Origin: "local", Cost: conversation.Cost{Prompt: 300, Context: 8192, Answer: 2048, Used: 1},
		Citations: []conversation.Citation{{Number: 1, Path: "organisasi.md", Kind: "markdown", FirstLine: 1, LastLine: 3, Heading: "Profil organisasi"}},
	})
	s.Close()
	return d, srv, id
}

// embedded are the texts of the embedding requests the server received.
func embedded(t *testing.T, srv *llmtest.Server) []string {
	t.Helper()
	var out []string
	for _, r := range srv.Requests() {
		if r.Path != "/api/embed" {
			continue
		}
		var body struct {
			Input []string `json:"input"`
		}
		if err := json.Unmarshal([]byte(r.Body), &body); err != nil {
			t.Fatal(err)
		}
		out = append(out, body.Input...)
	}
	return out
}

// tableLines is where the officers' table sits in the page.
func tableLines(t *testing.T) (first, last int) {
	t.Helper()
	lines := strings.Split(orgPage, "\n")
	for i, line := range lines {
		if line == "## Pengurus" {
			first = i + 1
		}
		if strings.HasPrefix(line, "Masa bakti") {
			last = i + 1
		}
	}
	if first == 0 || last == 0 {
		t.Fatal("the fixture has no officers' section")
	}
	return first, last
}

// listsTheTable reports whether any passage of the document is the table. An
// answer that cites nothing lists the passages the model was given.
func listsTheTable(doc map[string]any) bool {
	for _, c := range doc["citations"].([]any) {
		if strings.Contains(c.(map[string]any)["text"].(string), "Ketua") {
			return true
		}
	}
	return false
}

// citesTheTable reports whether the document's one citation is the table.
func citesTheTable(t *testing.T, doc map[string]any) bool {
	t.Helper()
	first, last := tableLines(t)
	cites := doc["citations"].([]any)
	if len(cites) != 1 {
		return false
	}
	c := cites[0].(map[string]any)
	return c["path"] == "organisasi.md" && int(c["first_line"].(float64)) >= first && int(c["last_line"].(float64)) <= last &&
		strings.Contains(c["text"].(string), "| Ketua | Budi Santoso |")
}

// 6.1: with re-ranking on, the second answer names the chairman and cites
// the table row, although the table is the fourth candidate of its file.
func TestFollowUpCitesTheTableWhenReranked(t *testing.T) {
	d, srv, id := orgDesk(t, config.RerankOn)
	before := len(embedded(t, srv))
	r := d.run("ask", "--no-index", "--json", "--session", id, "who is the chairman?")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if doc["answer"] != "The chairman is Budi Santoso [1]." || !citesTheTable(t, doc) {
		t.Fatalf("the answer does not cite the table: %v", doc)
	}
	if doc["reranked"] != true || doc["rerank_notice"] != "" || doc["mode"] != "hybrid" {
		t.Fatalf("reranked %v, notice %v, mode %v", doc["reranked"], doc["rerank_notice"], doc["mode"])
	}
	// The retrieval query is the question and the one before it; nothing
	// else was embedded.
	sent := embedded(t, srv)[before:]
	if want := []string{"who is the chairman? what is ikagai?"}; fmt.Sprint(sent) != fmt.Sprint(want) {
		t.Fatalf("embedded %q, want %q", sent, want)
	}
	// The model was shown every candidate, the table among them and fourth
	// of its file, and the prompt then held the table first.
	reqs := chatRequests(srv)
	if len(reqs) != 2 {
		t.Fatalf("%d chat requests", len(reqs))
	}
	var rank struct {
		Messages []llmtest.ChatMessage `json:"messages"`
	}
	if err := json.Unmarshal([]byte(reqs[0].Body), &rank); err != nil {
		t.Fatal(err)
	}
	passages := promptPassage.FindAllStringSubmatch(rank.Messages[len(rank.Messages)-1].Content, -1)
	table := 0
	for i, p := range passages {
		if strings.Contains(p[2], "Ketua") {
			table = i + 1
		}
	}
	if len(passages) != 4 || table != 4 {
		t.Fatalf("%d candidates, the table is number %d; want 4 and 4", len(passages), table)
	}
	// The counts of the document: three sources, none dropped by the budget.
	// The page keeps its share of three, with the table one of them.
	if doc["sources_used"] != 3.0 || doc["sources_dropped"] != 0.0 {
		t.Fatalf("sources %v used, %v dropped", doc["sources_used"], doc["sources_dropped"])
	}
	var answer struct {
		Messages []llmtest.ChatMessage `json:"messages"`
	}
	if err := json.Unmarshal([]byte(reqs[1].Body), &answer); err != nil {
		t.Fatal(err)
	}
	prompt := answer.Messages[len(answer.Messages)-1].Content
	sources := promptSource.FindAllStringSubmatch(prompt, -1)
	if len(sources) != 3 || !strings.Contains(sources[0][2], "| Ketua | Budi Santoso |") {
		t.Fatalf("the prompt's sources: %q", sources)
	}
	if n := strings.Count(prompt, `file="organisasi.md"`); n != 3 {
		t.Fatalf("%d passages of the page in the prompt", n)
	}
	// The text form says the same.
	r = d.run("ask", "--no-index", "--session", id, "who is the chairman?")
	wantStatus(t, r, exitOK)
	first, last := tableLines(t)
	if !strings.HasPrefix(r.stdout, "The chairman is Budi Santoso [1].\n\n[1] organisasi.md lines ") ||
		!strings.Contains(r.stdout, "Pengurus") || !strings.Contains(r.stdout, strconv.Itoa(first)) || !strings.Contains(r.stdout, strconv.Itoa(last)) {
		t.Fatalf("standard output %q (the table is lines %d-%d)", r.stdout, first, last)
	}
}

// The known limit, and the regression: when the caps apply to the fused
// order, the table is not a source. That is what happens with re-ranking
// off, and with a re-ranking call that keeps the fused order.
func TestFollowUpLosesTheTableWhenTheFusedOrderIsCapped(t *testing.T) {
	for name, c := range map[string]struct {
		rerank   string
		promote  bool
		reranked bool
	}{
		"re-ranking off":                    {config.RerankOff, true, false},
		"a call that keeps the fused order": {config.RerankOn, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			d, srv, id := orgDesk(t, c.rerank)
			srv.Set(func(s *llmtest.Server) { s.Answer = orgChat(c.promote) })
			r := d.run("ask", "--no-index", "--json", "--session", id, "who is the chairman?")
			wantStatus(t, r, exitOK)
			doc, _ := document(t, r.stdout)
			if doc["answer"] != "The notes do not name one." || listsTheTable(doc) || doc["reranked"] != c.reranked {
				t.Fatalf("%v", doc)
			}
			reqs := chatRequests(srv)
			if strings.Contains(reqs[len(reqs)-1].Body, "Budi Santoso") {
				t.Fatal("the table reached the prompt with the fused order capped")
			}
			if doc["sources_used"] != 3.0 || doc["sources_dropped"] != 0.0 {
				t.Fatalf("sources %v used, %v dropped", doc["sources_used"], doc["sources_dropped"])
			}
		})
	}
}

// The floor alone does not keep the table. At 0.50, the floor that was fixed
// before, the table at 0.4739 is not found at all, re-ranked or not.
func TestFollowUpAtTheOldFloorDoesNotFindTheTable(t *testing.T) {
	d, srv, id := orgDesk(t, config.RerankOn)
	wantStatus(t, d.run("config", "set", "--min-cosine", "0.5"), exitOK)
	r := d.run("ask", "--no-index", "--json", "--session", id, "who is the chairman?")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if doc["answer"] != "The notes do not name one." || listsTheTable(doc) || doc["sources_used"] != 3.0 {
		t.Fatalf("%v", doc)
	}
	for _, req := range chatRequests(srv) {
		if strings.Contains(req.Body, "Budi Santoso") {
			t.Fatal("the table was a candidate at the floor 0.50")
		}
	}
}

// 6.2: the chain. The third question names neither the organisation nor the
// chairman; its retrieval uses the two questions before it, and its answer
// still cites the organisation page.
func TestThirdTurnStillCitesTheOrganisationPage(t *testing.T) {
	d, srv, id := orgDesk(t, config.RerankOn)
	wantStatus(t, d.run("ask", "--no-index", "--session", id, "who is the chairman?"), exitOK)
	before := len(embedded(t, srv))
	r := d.run("ask", "--no-index", "--json", "--session", id, "and the secretary?")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if doc["answer"] != "The secretary is Sri Wahyuni [1]." || !citesTheTable(t, doc) {
		t.Fatalf("the third answer does not cite the page: %v", doc)
	}
	sent := embedded(t, srv)[before:]
	if want := []string{"and the secretary? who is the chairman? what is ikagai?"}; fmt.Sprint(sent) != fmt.Sprint(want) {
		t.Fatalf("embedded %q, want %q", sent, want)
	}
	// On its own the third question finds nothing: its subject is in the
	// two questions before it.
	r = d.run("ask", "--no-index", "--json", "xylophone")
	wantStatus(t, r, exitNoPassage)
	// A fourth question uses the last two, and no longer the first.
	before = len(embedded(t, srv))
	wantStatus(t, d.run("ask", "--no-index", "--session", id, "and the treasurer?"), exitOK)
	sent = embedded(t, srv)[before:]
	if want := []string{"and the treasurer? and the secretary? who is the chairman?"}; fmt.Sprint(sent) != fmt.Sprint(want) {
		t.Fatalf("embedded %q, want %q", sent, want)
	}
	if n := len(d.exchanges(id)); n != 4 {
		t.Fatalf("%d exchanges", n)
	}
}

// --- conversation-aware-retrieval 1.3: ask runs with the effective floor ---

// The passages a question returns are the ones at or above the floor of the
// model the index was embedded with, or above the setting when it is set.
func TestAskUsesTheEffectiveFloor(t *testing.T) {
	d, srv, _ := orgDesk(t, config.RerankOff)
	// No chat model: the passages found are listed, and the status is the
	// one of a question no model answered.
	wantStatus(t, d.run("config", "set", "--chat", "none"), exitOK)
	files := func(args ...string) (string, int) {
		t.Helper()
		r := d.run(append([]string{"ask", "--no-index", "--json"}, args...)...)
		doc, _ := document(t, r.stdout)
		var out []string
		for _, c := range doc["citations"].([]any) {
			m := c.(map[string]any)
			out = append(out, fmt.Sprintf("%s:%v", m["path"], m["first_line"]))
		}
		return strings.Join(out, " "), r.status
	}
	first, _ := tableLines(t)
	table := fmt.Sprintf("organisasi.md:%d", first)
	// The model's floor, 0.37 for qwen3: the opening at 0.55, the second
	// passage at 0.52, and the table at 0.47; the distractor at 0.33 is
	// below it. No word of the question is in the notes, so these are found
	// by meaning.
	got, status := files("who is the chairman?")
	if status != exitFailure || !strings.Contains(got, table) || strings.Contains(got, "klub.md") || strings.Count(got, ":") != 3 {
		t.Fatalf("at the model's floor: %q (status %d)", got, status)
	}
	// The setting, from the environment: 0.40 leaves the distractor out,
	// 0.50 the table too, and 0.60 everything.
	for floor, want := range map[string]int{"0.4": 3, "0.5": 2, "0.6": 0} {
		d.environ["IDXR_MIN_COSINE"] = floor
		got, status := files("who is the chairman?")
		if status != exitFailure || strings.Count(got, ":") != want || strings.Contains(got, "klub.md") ||
			strings.Contains(got, table) != (want == 3) {
			t.Fatalf("at the floor %s: %q (status %d)", floor, got, status)
		}
	}
	delete(d.environ, "IDXR_MIN_COSINE")
	// The setting in the file does the same for the next question.
	wantStatus(t, d.run("config", "set", "--min-cosine", "0.5"), exitOK)
	if got, _ := files("who is the chairman?"); strings.Count(got, ":") != 2 {
		t.Fatalf("with the setting written: %q", got)
	}
	wantStatus(t, d.run("config", "set", "--min-cosine", "0"), exitOK)

	// The configuration now names another model, and the index is not
	// brought up to date. Its vectors are the old model's, so they are not
	// scored at all: no floor, of either model, is applied to them, the
	// question is not embedded, and the run says why.
	wantStatus(t, d.run("config", "set", "--embed-model", "nomic-embed-text"), exitOK)
	before := len(embedded(t, srv))
	r := d.run("ask", "--no-index", "--json", "who is the chairman?")
	wantStatus(t, r, exitFailure)
	doc, _ := document(t, r.stdout)
	if doc["mode"] != "keyword" || len(doc["citations"].([]any)) != 0 {
		t.Fatalf("%v", doc)
	}
	if warnings := fmt.Sprint(doc["warnings"]); !strings.Contains(warnings, "the index was embedded with qwen3-embedding:8b") ||
		!strings.Contains(warnings, "nomic-embed-text") {
		t.Fatalf("warnings %v", doc["warnings"])
	}
	if sent := embedded(t, srv)[before:]; len(sent) != 0 {
		t.Fatalf("the question was embedded for vectors of another model: %q", sent)
	}
}
