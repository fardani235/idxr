package llm_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

// Token budgeting, task 1.1: a letter or a space at three per token, a digit
// or an ASCII punctuation mark at one, every other character at one and a
// half, rounded up, plus one.
func TestEstimateFormula(t *testing.T) {
	for _, c := range []struct {
		text string
		want int
	}{
		{"", 1},
		{"a", 2},
		{"abc", 2},
		{"abcd", 3},
		{"abcdef", 3},
		{"abcdefg", 4},
		{strings.Repeat("x", 300), 101},
		{"日", 3},        // 1.5 rounds up to 2
		{"日本", 4},       // 3
		{"日本語", 6},      // 4.5 rounds up to 5
		{"🚀", 3},        // one character, whatever its bytes
		{"abc日本", 5},    // 1 + 3
		{"ab日", 4},      // 2/3 + 1.5 rounds up to 3
		{"\n\t ", 2},    // white space is ASCII
		{"\xff\xfe", 4}, // two bytes that are not text: two characters
		{"a\xffb", 4},   // 2/3 + 1.5 rounds up to 3
		{"é", 3},       // a letter and a combining mark: 1/3 + 1.5 rounds up to 2
		{"​‍", 4},       // invisible characters still cost
		{"123", 4},      // a digit is a token
		{"1.5", 4},      // and so is a punctuation mark
		{"1,000", 6},    // digits and a comma: five tokens, plus one
		{"a1", 3},       // a third and one, plus one
	} {
		if got := llm.Estimate(c.text); got != c.want {
			t.Errorf("Estimate(%q) = %d, want %d", c.text, got, c.want)
		}
	}
}

// measured holds texts and the token count a real tokenizer gave them.
//
// The counts were measured on 2026-12-05 from the tokenizers of qwen3:0.6b
// and qwen2.5-coder:3b, through Ollama 0.34.4, with the text sent as a raw
// prompt and the service's prompt_eval_count read back. The two models gave
// the same count for every text. The tokenizers of the API models were not
// measured: they are not available without a download.
var measured = []struct {
	name   string
	text   string
	tokens int
}{
	{"english", "The floor price was decided in March: no plan is sold below cost, and the yearly discount is capped at twenty percent.", 25},
	{"english code", "func healthz(w http.ResponseWriter, r *http.Request) {\n\tw.WriteHeader(http.StatusOK)\n\tfmt.Fprintln(w, \"ok\")\n}\n", 27},
	{"english capitals", "THE QUICK BROWN FOX JUMPS OVER THE LAZY DOG AND KEEPS RUNNING THROUGH THE FIELD", 22},
	{"english identifiers", "getUserByIdOrThrow handleHttpRequestTimeout XMLHttpRequestFactoryBean parseISO8601Duration", 17},
	{"english address", "https://example.com/api/v2/users/12345/orders?status=open&sort=-created_at&page=3#top", 28},
	{"short", "ok", 1},
	{"indonesian", "Keputusan harga ditetapkan pada bulan Maret: tidak ada paket yang dijual di bawah biaya, dan diskon tahunan dibatasi dua puluh persen.", 41},
	{"french", "Le prix plancher a été décidé en mars : aucune offre n'est vendue à perte, déjà réglé.", 25},
	{"chinese", "定价决定是在三月做出的：任何套餐都不得低于成本出售，年度折扣上限为百分之二十。", 23},
	{"japanese", "価格の下限は三月に決定されました。どのプランも原価を下回って販売されることはありません。", 27},
	{"korean", "가격 하한선은 3월에 결정되었습니다. 어떤 요금제도 원가 이하로 판매되지 않습니다.", 27},
	{"russian", "Минимальная цена была определена в марте: ни один тариф не продаётся ниже себестоимости.", 30},
	{"arabic", "تم تحديد السعر الأدنى في مارس: لا تباع أي خطة بأقل من التكلفة.", 27},
	{"thai", "ราคาขั้นต่ำถูกกำหนดในเดือนมีนาคม ไม่มีแผนใดขายต่ำกว่าต้นทุน", 35},
	{"hindi", "न्यूनतम मूल्य मार्च में तय किया गया था: कोई भी योजना लागत से कम पर नहीं बेची जाती।", 76},
	{"emoji", "🚀🔥✅ 🎉🎉 👩‍💻 🇮🇩 👍🏽", 19},
	{"mixed", "Rollback (ロールバック) = redeploy the previous image tag 🚀; migrasi basis data hanya maju, 所以不运行 down migration.", 34},
	{"symbols", "{}[]();<>!=&&||+-*/%^~`@#$\\|?:.,'\"", 19},
	{"json", `{"id": 1001, "name": "floor", "tags": ["a", "b"], "ok": true, "price": 19.99}`, 39},
	{"markdown table", "| Plan | Price | Seats |\n|------|-------|-------|\n| Team | $49 | 10 |\n| Org | $199 | 50 |\n", 37},
}

// Token budgeting, task 1.1: on English, Indonesian, CJK, emoji, and mixed
// texts the estimate is not below the model's own count.
func TestEstimateIsNotBelowTheModelsCount(t *testing.T) {
	for _, m := range measured {
		if got := llm.Estimate(m.text); got < m.tokens {
			t.Errorf("%s: the estimate is %d and the model counts %d", m.name, got, m.tokens)
		}
	}
}

// Token budgeting, task 1.1: ASCII prose is counted too high, not closely.
// Against a tokenizer that spends a token on four bytes the estimate is a
// third above, and against the measured counts it is above as well.
func TestEstimateOvercountsASCIIText(t *testing.T) {
	for _, m := range measured {
		if !strings.HasPrefix(m.name, "english") || m.name == "english code" {
			continue
		}
		got, fourBytes := llm.Estimate(m.text), (len(m.text)+3)/4
		if got <= fourBytes || got*3 < fourBytes*4 {
			t.Errorf("%s: the estimate %d is not a third above %d", m.name, got, fourBytes)
		}
		if got <= m.tokens {
			t.Errorf("%s: the estimate %d does not overcount the model's %d", m.name, got, m.tokens)
		}
	}
}

// The estimate is not an upper bound on every text. The estimate spends one
// token on each digit and on each ASCII punctuation mark, but only a third on
// each letter. A tokenizer spends close to a token on each character of a
// hexadecimal number or base64, whose letters are letters to the estimate,
// which is three times what is counted for those characters. These texts,
// measured like the others, are kept here so the limit is known and not
// rediscovered: the estimate is below the model's count on them, and never by
// more than that factor of three.
//
// A character costs a byte-level tokenizer at most one token for each of its
// bytes: one for an ASCII character, against the third the estimate counts,
// and four at most for any other, against one and a half. So three is the
// bound for any text.
func TestEstimateKnownLimits(t *testing.T) {
	for _, m := range []struct {
		name   string
		text   string
		tokens int
	}{
		{"numbers", "2026-12-05T15:46:15+07:00 3.14159265358979 0x7ffe5367e044 1,000,000", 65},
		{"csv", "id,price,qty\n1001,19.99,3\n1002,5.25,12\n1003,104.50,1\n1004,0.99,250\n", 60},
		{"identifiers", "550e8400-e29b-41d4-a716-446655440000 6ba7b810-9dad-11d1-80b4-00c04fd430c8", 67},
	} {
		got := llm.Estimate(m.text)
		if got >= m.tokens {
			t.Errorf("%s: the estimate %d now covers the model's %d; move the text to the measured table", m.name, got, m.tokens)
		}
		if m.tokens > 3*got {
			t.Errorf("%s: the model's %d is more than three times the estimate %d", m.name, m.tokens, got)
		}
		if len(m.text) > 3*got {
			t.Errorf("%s: %d bytes is more than three times the estimate %d", m.name, len(m.text), got)
		}
	}
}

// The sum of the parts is not below the whole, which is what lets a prompt be
// counted piece by piece, and a longer text never costs less.
func TestEstimateAddsUp(t *testing.T) {
	texts := []string{"", "a", "ab", "abc", "日", "日本", "🚀 go", "\xff", strings.Repeat("x", 100), "é", "one two three"}
	for _, m := range measured {
		texts = append(texts, m.text)
	}
	for _, a := range texts {
		if llm.Estimate(a) < 1 {
			t.Fatalf("Estimate(%q) = %d", a, llm.Estimate(a))
		}
		for _, b := range texts {
			whole, parts := llm.Estimate(a+b), llm.Estimate(a)+llm.Estimate(b)
			if whole > parts {
				t.Fatalf("Estimate(%q+%q) = %d, above the parts' %d", a, b, whole, parts)
			}
			if whole < llm.Estimate(a) {
				t.Fatalf("Estimate(%q+%q) = %d, below the first part's %d", a, b, whole, llm.Estimate(a))
			}
		}
	}
}

// Any bytes at all have a count: it is positive, it is within the bounds the
// formula gives, and counting never fails.
func FuzzEstimate(f *testing.F) {
	for _, m := range measured {
		f.Add(m.text, "tail")
	}
	f.Add("\xff\xfe\x00", "")
	f.Add("", strings.Repeat("🚀", 50))
	f.Fuzz(func(t *testing.T, a, b string) {
		ea, eb, whole := llm.Estimate(a), llm.Estimate(b), llm.Estimate(a+b)
		if ea < 1 || eb < 1 {
			t.Fatalf("%d %d", ea, eb)
		}
		// Two halves of a character that was cut in two are two characters,
		// so the whole can only be compared when the cut is between characters.
		if utf8.ValidString(a) || utf8.ValidString(b) {
			if whole > ea+eb || whole < ea || whole < eb {
				t.Fatalf("whole %d, parts %d and %d", whole, ea, eb)
			}
		}
		// At least a third of a token for each character, and at most one and
		// a half, plus the one.
		n := utf8.RuneCountInString(a)
		if ea < n/3+1 || ea > n+(n+1)/2+1 {
			t.Fatalf("%d characters estimated at %d", n, ea)
		}
	})
}

// One layer counts: the counter of every model is the estimate in this build,
// and it says that it is one.
func TestCounterIsTheEstimate(t *testing.T) {
	for _, model := range []string{"", "llama3.2", "gpt-4o", "claude-opus-4"} {
		c := llm.CounterFor(model)
		if c.Exact() {
			t.Errorf("%q has an exact counter in a build without a tokenizer", model)
		}
		for _, m := range measured {
			if c.Count(m.text) != llm.Estimate(m.text) {
				t.Errorf("%q counts %q differently from the estimate", model, m.name)
			}
		}
	}
}

// The reserve is a quarter of the window, never below 512 and never above
// 4096.
func TestAnswerReserve(t *testing.T) {
	for window, want := range map[int]int{
		0: 512, 1: 512, 512: 512, 2047: 512, 2048: 512, 2052: 513, 4096: 1024, 8192: 2048,
		16384: 4096, 16388: 4096, 32768: 4096, 128000: 4096, 1000000: 4096,
	} {
		if got := llm.AnswerReserve(window); got != want {
			t.Errorf("the reserve of %d is %d, want %d", window, got, want)
		}
		if b := llm.NewBudget(window); b.Context != window || b.Answer != want {
			t.Errorf("NewBudget(%d) = %+v", window, b)
		}
	}
}

// The table of known models is small, matches the start of a name whatever
// its case, and prefers the longest start.
func TestKnownContext(t *testing.T) {
	for model, want := range map[string]int{
		"gpt-4o":                    128000,
		"gpt-4o-mini":               128000,
		"GPT-4o-2024-08-06":         128000,
		" gpt-4o ":                  128000,
		"gpt-4.1":                   1000000,
		"gpt-4.1-mini":              1000000,
		"gpt-4-turbo":               128000,
		"gpt-4-turbo-preview":       128000,
		"gpt-4":                     8192,
		"gpt-4-0613":                8192,
		"gpt-3.5-turbo":             16385,
		"gpt-3.5-turbo-0125":        16385,
		"claude-sonnet-4-5":         200000,
		"gpt-3.5-turbo-16k-0613":    16385,
		"gpt-3.5-turbo-0613":        4096,
		"gpt-3.5-turbo-instruct":    4096,
		"claude-2.1":                100000,
		"claude-instant-1.2":        100000,
		"claude-3-5-haiku-20241022": 200000,
	} {
		if got, ok := llm.KnownContext(model); !ok || got != want {
			t.Errorf("%q: %d %v, want %d", model, got, ok, want)
		}
	}
	for _, model := range []string{"", "gpt", "gpt-3", "llama3.2", "my-gpt-4o", "claude", "o3-mini", "text-embedding-3-small", "gpt-test"} {
		if got, ok := llm.KnownContext(model); ok {
			t.Errorf("%q is in the table with %d", model, got)
		}
	}
	// No listed window is above what the setting accepts.
	for _, model := range []string{"gpt-4o", "gpt-4.1", "gpt-4-turbo", "gpt-4", "gpt-3.5-turbo", "claude-x"} {
		if got, _ := llm.KnownContext(model); got < 1 || got > llm.MaxContextTokens {
			t.Errorf("%q: %d", model, got)
		}
	}
}

func resolve(t *testing.T, chat llm.Chat, configured int) (int, llm.ContextSource) {
	t.Helper()
	return llm.Context(context.Background(), chat, configured)
}

// Token budgeting, task 2.1: the window comes from the setting, then the
// local service, then the table of known remote models, then 8192.
func TestContextOrder(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("big:7b", 1), llmtest.ChatModel("gpt-4o", 1))
	defer srv.Close()
	srv.ContextLength = 40960
	local, remote := localAt(t, srv.URL), remoteAt(t, srv.URL+"/v1", "")

	check := func(name string, chat llm.Chat, configured, want int, source llm.ContextSource) {
		t.Helper()
		if got, from := resolve(t, chat, configured); got != want || from != source {
			t.Errorf("%s: %d from %q, want %d from %q", name, got, from, want, source)
		}
	}
	// 1. The setting wins, for a local model and for a remote one, known or not.
	check("setting, local", local.Chat("big:7b"), 4096, 4096, llm.ContextFromSetting)
	check("setting, known remote", remote.Chat("gpt-4o"), 4096, 4096, llm.ContextFromSetting)
	check("setting, unknown remote", remote.Chat("mystery"), 300000, 300000, llm.ContextFromSetting)
	check("setting, no chat", nil, 4096, 4096, llm.ContextFromSetting)
	if n := srv.Count("/api/show"); n != 0 {
		t.Fatalf("the service was asked %d times though the window was set", n)
	}
	// 2. The local service.
	check("local service", local.Chat("big:7b"), 0, 40960, llm.ContextFromLocal)
	// 3. The table, for a remote model.
	check("known remote", remote.Chat("gpt-4o"), 0, 128000, llm.ContextFromTable)
	// 4. The fallback.
	check("unknown remote", remote.Chat("mystery"), 0, 8192, llm.ContextFallback)
	check("no chat", nil, 0, 8192, llm.ContextFallback)
	check("a negative setting is not a setting", remote.Chat("mystery"), -5, 8192, llm.ContextFallback)
	// A setting above the bound is held to it, whoever built the chat.
	check("setting above the bound", remote.Chat("mystery"), 5_000_000, llm.MaxContextTokens, llm.ContextFromSetting)

	// A remote model is never looked up at the local service.
	before := srv.Count("/api/show")
	remote.Chat("gpt-4o").Budget()
	remote.Chat("mystery").Budget()
	if srv.Count("/api/show") != before {
		t.Fatal("a remote chat asked the local service for its window")
	}
}

// Token budgeting, task 2.1: a local model smaller than 8192 is used as the
// service reports it, and one the service says nothing about gets the
// fallback, never the table of API models.
func TestLocalContextIsUsedAsReported(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("small:1b", 1), llmtest.ChatModel("gpt-4o", 1))
	defer srv.Close()
	local := localAt(t, srv.URL)

	srv.Set(func(s *llmtest.Server) { s.ContextLength = 2048 })
	chat := local.Chat("small:1b")
	if got, from := resolve(t, chat, 0); got != 2048 || from != llm.ContextFromLocal {
		t.Fatalf("%d from %q", got, from)
	}
	if b := chat.Budget(); b.Context != 2048 || b.Answer != 512 {
		t.Fatalf("budget %+v", b)
	}

	// No window in the description: the fallback, even for a local model
	// whose name starts like an API model's.
	srv.Set(func(s *llmtest.Server) { s.ContextLength = 0 })
	if got, from := resolve(t, local.Chat("gpt-4o"), 0); got != 8192 || from != llm.ContextFallback {
		t.Fatalf("%d from %q", got, from)
	}
	// A model that is not installed: the fallback.
	if got, from := resolve(t, local.Chat("absent"), 0); got != 8192 || from != llm.ContextFallback {
		t.Fatalf("%d from %q", got, from)
	}
}

// The local lookup is made once for a chat and kept for the run: a second
// question does not ask again, whether the first lookup found a window or
// found none.
func TestLocalContextIsAskedOnce(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("m", 1))
	defer srv.Close()
	srv.ContextLength = 16384
	local := localAt(t, srv.URL)

	chat := local.Chat("m")
	for i := 0; i < 3; i++ {
		if b := chat.Budget(); b.Context != 16384 || b.Answer != 4096 {
			t.Fatalf("budget %+v", b)
		}
		if _, err := collect(t, chat, context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := srv.Count("/api/show"); n != 1 {
		t.Fatalf("the service was asked %d times", n)
	}
	// The answer is kept even when the service would now say something else.
	srv.Set(func(s *llmtest.Server) { s.ContextLength = 4096 })
	if b := chat.Budget(); b.Context != 16384 {
		t.Fatalf("budget %+v after the service changed", b)
	}

	// A lookup that found nothing is kept as well: the fallback, asked once.
	srv.Set(func(s *llmtest.Server) { s.ContextLength = 0 })
	none := local.Chat("m")
	for i := 0; i < 3; i++ {
		if b := none.Budget(); b.Context != 8192 {
			t.Fatalf("budget %+v", b)
		}
	}
	if n := srv.Count("/api/show"); n != 2 {
		t.Fatalf("the service was asked %d times in all", n)
	}
	// It is one request, without a retry, even when the service fails in a
	// way a retry could mend.
	srv.Fail("/api/show", -1, 503, "")
	failing := local.Chat("m")
	if b := failing.Budget(); b.Context != 8192 {
		t.Fatalf("budget %+v", b)
	}
	failing.Budget()
	if n := srv.Count("/api/show"); n != 3 {
		t.Fatalf("a failing lookup was made %d times", n-2)
	}
}

// Concurrent first uses of one chat make one lookup between them.
func TestLocalContextConcurrentFirstUse(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("m", 1))
	defer srv.Close()
	srv.ContextLength = 32768
	chat := localAt(t, srv.URL).Chat("m")
	done := make(chan llm.Budget, 16)
	for i := 0; i < cap(done); i++ {
		go func() { done <- chat.Budget() }()
	}
	for i := 0; i < cap(done); i++ {
		if b := <-done; b.Context != 32768 {
			t.Fatalf("budget %+v", b)
		}
	}
	if n := srv.Count("/api/show"); n != 1 {
		t.Fatalf("the service was asked %d times", n)
	}
}

// A service that does not answer the lookup holds a question for the lookup's
// bound and no longer, and the fallback is then kept. A lookup the caller
// cancelled is not an answer: it is made again.
func TestLocalContextLookupIsBounded(t *testing.T) {
	defer llm.SetContextLookupTimeout(150 * time.Millisecond)()
	srv := llmtest.NewServer(llmtest.ChatModel("m", 1))
	defer srv.Close()
	defer close(srv.Release)
	srv.ContextLength = 32768
	srv.BlockShow = true
	local := localAt(t, srv.URL)

	// Cancelled by the caller: the fallback for now, and nothing is kept.
	chat := local.Chat("m")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if b := llm.BudgetFor(ctx, chat); b.Context != 8192 {
		t.Fatalf("budget %+v", b)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 20*time.Millisecond)
	start := time.Now()
	llm.BudgetFor(ctx, chat)
	cancel()
	if time.Since(start) > 2*time.Second {
		t.Fatalf("a cancelled lookup took %v", time.Since(start))
	}
	srv.Set(func(s *llmtest.Server) { s.BlockShow = false })
	if b := chat.Budget(); b.Context != 32768 {
		t.Fatalf("budget %+v: the cancelled lookup was kept", b)
	}

	// Not answered in time: the fallback, and it is kept.
	srv.Set(func(s *llmtest.Server) { s.BlockShow = true })
	slow := local.Chat("m")
	start = time.Now()
	if b := slow.Budget(); b.Context != 8192 {
		t.Fatalf("budget %+v", b)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("the lookup took %v", took)
	}
	before := srv.Count("/api/show")
	srv.Set(func(s *llmtest.Server) { s.BlockShow = false })
	if b := slow.Budget(); b.Context != 8192 || srv.Count("/api/show") != before {
		t.Fatalf("budget %+v, %d more lookups", b, srv.Count("/api/show")-before)
	}
}

// The service's description of a model is not trusted. A window is a whole
// number above zero under a key ending in .context_length; anything else is
// no window, and a number above the bound is held to the bound. A broken or
// hostile description never fails the question and never sets a window the
// tool would not accept from its own setting.
func TestLocalContextFromAnUntrustedDescription(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("m", 1))
	defer srv.Close()
	local := localAt(t, srv.URL)
	big := strings.Repeat("9", 400)
	for _, c := range []struct {
		name, body string
		want       int
		source     llm.ContextSource
	}{
		{"a window", `{"model_info":{"general.architecture":"qwen3","qwen3.context_length":40960}}`, 40960, llm.ContextFromLocal},
		{"no architecture", `{"model_info":{"llama.context_length":4096}}`, 4096, llm.ContextFromLocal},
		{"a window of one", `{"model_info":{"x.context_length":1}}`, 1, llm.ContextFromLocal},
		{"the architecture's key wins", `{"model_info":{"general.architecture":"b","a.context_length":1024,"b.context_length":8000,"c.context_length":2048}}`, 8000, llm.ContextFromLocal},
		{"the smallest of several", `{"model_info":{"a.context_length":65536,"b.context_length":2048,"c.context_length":32768}}`, 2048, llm.ContextFromLocal},
		{"the smallest when the architecture has none", `{"model_info":{"general.architecture":"z","a.context_length":65536,"b.context_length":4096}}`, 4096, llm.ContextFromLocal},
		{"an unusable value beside a usable one", `{"model_info":{"a.context_length":-1,"b.context_length":"8192","c.context_length":4096}}`, 4096, llm.ContextFromLocal},
		{"above the bound", `{"model_info":{"x.context_length":1000001}}`, llm.MaxContextTokens, llm.ContextFromLocal},
		{"far above the bound", `{"model_info":{"x.context_length":9223372036854775807}}`, llm.MaxContextTokens, llm.ContextFromLocal},
		{"overflowing", `{"model_info":{"x.context_length":` + big + `}}`, 8192, llm.ContextFallback},
		{"zero", `{"model_info":{"x.context_length":0}}`, 8192, llm.ContextFallback},
		{"negative", `{"model_info":{"x.context_length":-4096}}`, 8192, llm.ContextFallback},
		{"a fraction", `{"model_info":{"x.context_length":4096.5}}`, 8192, llm.ContextFallback},
		{"an exponent", `{"model_info":{"x.context_length":1e5}}`, 8192, llm.ContextFallback},
		{"a string", `{"model_info":{"x.context_length":"4096"}}`, 8192, llm.ContextFallback},
		{"null", `{"model_info":{"x.context_length":null}}`, 8192, llm.ContextFallback},
		{"true", `{"model_info":{"x.context_length":true}}`, 8192, llm.ContextFallback},
		{"a list", `{"model_info":{"x.context_length":[4096]}}`, 8192, llm.ContextFallback},
		{"an object", `{"model_info":{"x.context_length":{"value":4096}}}`, 8192, llm.ContextFallback},
		{"the key alone", `{"model_info":{"context_length":4096}}`, 8192, llm.ContextFallback},
		{"a key that only contains it", `{"model_info":{"x.context_length_max":4096,"x.context_lengthy":1}}`, 8192, llm.ContextFallback},
		{"outside model_info", `{"x.context_length":4096,"details":{"x.context_length":4096}}`, 8192, llm.ContextFallback},
		{"model_info is a list", `{"model_info":[{"x.context_length":4096}]}`, 8192, llm.ContextFallback},
		{"model_info is a string", `{"model_info":"x.context_length=4096"}`, 8192, llm.ContextFallback},
		{"no model_info", `{"capabilities":["completion"]}`, 8192, llm.ContextFallback},
		{"an empty object", `{}`, 8192, llm.ContextFallback},
		{"null document", `null`, 8192, llm.ContextFallback},
		{"not JSON", `<html>503</html>`, 8192, llm.ContextFallback},
		{"cut short", `{"model_info":{"x.context_length":40`, 8192, llm.ContextFallback},
		{"escape sequences", "{\"model_info\":{\"\x1b[2J.context_length\":\"\x1b]0;x\x07\"}}", 8192, llm.ContextFallback},
		{"deeply nested", `{"model_info":` + strings.Repeat(`{"a":`, 5000) + `1` + strings.Repeat(`}`, 5000) + `}`, 8192, llm.ContextFallback},
	} {
		srv.Set(func(s *llmtest.Server) { s.ShowBody = c.body })
		chat := local.Chat("m")
		got, from := resolve(t, chat, 0)
		if got != c.want || from != c.source {
			t.Errorf("%s: %d from %q, want %d from %q", c.name, got, from, c.want, c.source)
		}
		if b := chat.Budget(); b.Context != c.want || b.Answer < 512 || b.Answer > 4096 {
			t.Errorf("%s: budget %+v", c.name, b)
		}
	}
}

// A description larger than the bound is not read into memory to find a
// number: it is no window.
func TestLocalContextDescriptionIsBounded(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("m", 1))
	defer srv.Close()
	local := localAt(t, srv.URL)

	// Just under the bound, the window after a long license is still found.
	pad := strings.Repeat("x", llm.MaxShowBytes-200)
	srv.Set(func(s *llmtest.Server) {
		s.ShowBody = `{"license":"` + pad + `","model_info":{"x.context_length":4096}}`
	})
	if got, from := resolve(t, local.Chat("m"), 0); got != 4096 || from != llm.ContextFromLocal {
		t.Fatalf("under the bound: %d from %q", got, from)
	}
	// Over it, there is none.
	pad = strings.Repeat("x", llm.MaxShowBytes+1)
	srv.Set(func(s *llmtest.Server) {
		s.ShowBody = `{"license":"` + pad + `","model_info":{"x.context_length":4096}}`
	})
	if got, from := resolve(t, local.Chat("m"), 0); got != 8192 || from != llm.ContextFallback {
		t.Fatalf("over the bound: %d from %q", got, from)
	}
}

// The lookup sends the model name and nothing else, to the local service
// only, and carries no key.
func TestLocalContextLookupSendsOnlyTheModelName(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("big:7b", 1))
	defer srv.Close()
	srv.ContextLength = 8192
	localAt(t, srv.URL).Chat("big:7b").Budget()
	var show []llmtest.Request
	for _, r := range srv.Requests() {
		if r.Path == "/api/show" {
			show = append(show, r)
		}
	}
	if len(show) != 1 || show[0].Method != "POST" || show[0].Auth != "" || show[0].Body != `{"model":"big:7b"}` {
		t.Fatalf("%+v", show)
	}
}

// Token budgeting, task 4.1: the local request carries num_ctx equal to the
// window and num_predict equal to the reserve; the remote request carries
// max_tokens equal to the reserve.
func TestRequestLimits(t *testing.T) {
	type localBody struct {
		Options map[string]json.Number `json:"options"`
	}
	type remoteBody struct {
		MaxTokens   *json.Number `json:"max_tokens"`
		Temperature *json.Number `json:"temperature"`
		NumCtx      *json.Number `json:"num_ctx"`
		Options     *json.RawMessage
	}
	last := func(srv *llmtest.Server, path string, into any) {
		t.Helper()
		reqs := srv.Requests()
		for i := len(reqs) - 1; i >= 0; i-- {
			if reqs[i].Path == path {
				dec := json.NewDecoder(strings.NewReader(reqs[i].Body))
				dec.UseNumber()
				if err := dec.Decode(into); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		t.Fatalf("no request to %s", path)
	}

	for _, c := range []struct {
		name               string
		reported, setting  int
		wantCtx, wantReply int
	}{
		{"the reported window", 40960, 0, 40960, 4096},
		{"a reported window below 8192", 2048, 0, 2048, 512},
		{"a reported window of 4096", 4096, 0, 4096, 1024},
		{"nothing reported", 0, 0, 8192, 2048},
		{"the setting over the reported window", 40960, 6000, 6000, 1500},
		{"the setting alone", 0, 131072, 131072, 4096},
	} {
		srv := llmtest.NewServer(llmtest.ChatModel("m", 1))
		srv.ContextLength = c.reported
		chat := localAt(t, srv.URL).ChatWithContext("m", c.setting)
		if _, err := collect(t, chat, context.Background()); err != nil {
			t.Fatal(err)
		}
		var body localBody
		last(srv, "/api/chat", &body)
		if body.Options["num_ctx"].String() != fmt.Sprint(c.wantCtx) || body.Options["num_predict"].String() != fmt.Sprint(c.wantReply) {
			t.Errorf("%s: options %v, want num_ctx %d and num_predict %d", c.name, body.Options, c.wantCtx, c.wantReply)
		}
		if body.Options["temperature"].String() != "0" {
			t.Errorf("%s: temperature %v", c.name, body.Options["temperature"])
		}
		if b := chat.Budget(); b.Context != c.wantCtx || b.Answer != c.wantReply {
			t.Errorf("%s: the budget %+v is not what was requested", c.name, b)
		}
		srv.Close()
	}

	for _, c := range []struct {
		model     string
		setting   int
		wantReply int
	}{
		{"gpt-4o", 0, 4096},
		{"gpt-4", 0, 2048},
		{"gpt-3.5-turbo", 0, 4096},
		{"mystery", 0, 2048},
		{"mystery", 2048, 512},
		{"mystery", 4000, 1000},
		{"gpt-4o", 1000, 512},
	} {
		srv := llmtest.NewServer()
		srv.Key = "sk-test"
		chat := remoteAt(t, srv.URL+"/v1", "sk-test").ChatWithContext(c.model, c.setting)
		if _, err := collect(t, chat, context.Background()); err != nil {
			t.Fatal(err)
		}
		var body remoteBody
		last(srv, "/v1/chat/completions", &body)
		if body.MaxTokens == nil || body.MaxTokens.String() != fmt.Sprint(c.wantReply) {
			t.Errorf("%s with %d: max_tokens %v, want %d", c.model, c.setting, body.MaxTokens, c.wantReply)
		}
		if body.Temperature == nil || body.Temperature.String() != "0" {
			t.Errorf("%s: temperature %v", c.model, body.Temperature)
		}
		// The local service's options mean nothing to an API endpoint.
		if body.NumCtx != nil || body.Options != nil {
			t.Errorf("%s: the remote request carries local options", c.model)
		}
		if chat.Budget().Answer != c.wantReply {
			t.Errorf("%s: the budget %+v is not what was requested", c.model, chat.Budget())
		}
		if n := srv.Count("/api/show"); n != 0 {
			t.Errorf("%s: a remote chat asked the local service %d times", c.model, n)
		}
		srv.Close()
	}
}

// Token budgeting: a nil chat is given the fallback budget, as Context gives
// it the fallback window, rather than panicking.
func TestBudgetForNilChat(t *testing.T) {
	b := llm.BudgetFor(context.Background(), nil)
	if b.Context != llm.FallbackContextTokens {
		t.Fatalf("the window is %d, want the fallback %d", b.Context, llm.FallbackContextTokens)
	}
	if b.Answer != 2048 {
		t.Fatalf("the reserve is %d, want 2048", b.Answer)
	}
}
