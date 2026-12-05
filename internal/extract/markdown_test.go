package extract

import (
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Task 2.2: nested headings, a code block inside a section, a block with no
// language.
func TestParseMarkdown(t *testing.T) {
	type sec struct {
		path  string
		text  string
		langs []string
	}
	cases := []struct {
		name string
		src  string
		want []sec
	}{
		{
			name: "nested headings",
			src:  "intro\n# Pricing\ntext\n## Floor\nfloor text\n### Deep\nd\n## Tiers\nt\n# Other\no\n",
			want: []sec{
				{"", "intro\n", nil},
				{"Pricing", "# Pricing\ntext\n", nil},
				{"Pricing / Floor", "## Floor\nfloor text\n", nil},
				{"Pricing / Floor / Deep", "### Deep\nd\n", nil},
				{"Pricing / Tiers", "## Tiers\nt\n", nil},
				{"Other", "# Other\no\n", nil},
			},
		},
		{
			name: "code block inside a section keeps its content and label",
			src:  "# A\n```go\n# not a heading\nfunc main() {}\n```\nafter\n## B\n",
			want: []sec{
				{"A", "# A\n```go\n# not a heading\nfunc main() {}\n```\nafter\n", []string{"go"}},
				{"A / B", "## B\n", nil},
			},
		},
		{
			name: "block with no language",
			src:  "# A\n```\nplain\n```\n~~~python title\nx\n~~~\n",
			want: []sec{{"A", "# A\n```\nplain\n```\n~~~python title\nx\n~~~\n", []string{"", "python"}}},
		},
		{
			name: "longer fence is not closed by a shorter one",
			src:  "````md\n```\n# inside\n```\n````\n# Out\n",
			want: []sec{{"", "````md\n```\n# inside\n```\n````\n", []string{"md"}}, {"Out", "# Out\n", nil}},
		},
		{
			name: "unclosed fence runs to the end",
			src:  "# A\n```sh\n# comment\n",
			want: []sec{{"A", "# A\n```sh\n# comment\n", []string{"sh"}}},
		},
		{
			name: "setext headings",
			src:  "Title\n=====\nbody\n\nSub\n---\nmore\n",
			want: []sec{{"Title", "Title\n=====\nbody\n\n", nil}, {"Title / Sub", "Sub\n---\nmore\n", nil}},
		},
		{
			name: "front matter, rules, lists, and tables are not headings",
			src:  "---\ntitle: x\n---\npara\n\n---\n- item\n---\n| a |\n|---|\n#hashtag\n####### seven\n",
			want: []sec{{"", "---\ntitle: x\n---\npara\n\n---\n- item\n---\n| a |\n|---|\n#hashtag\n####### seven\n", nil}},
		},
		{
			name: "closing hashes and CRLF",
			src:  "# Title ##\r\nbody\r\n## C# \r\n",
			want: []sec{{"Title", "# Title ##\r\nbody\r\n", nil}, {"Title / C#", "## C# \r\n", nil}},
		},
		{
			name: "level skip resets the path",
			src:  "### Deep first\n# Top\n",
			want: []sec{{"Deep first", "### Deep first\n", nil}, {"Top", "# Top\n", nil}},
		},
		{name: "empty", src: "", want: nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ParseMarkdown(c.src)
			var have []sec
			var joined strings.Builder
			for _, s := range got {
				var langs []string
				for _, b := range s.Blocks {
					langs = append(langs, b.Lang)
				}
				have = append(have, sec{s.Path(), c.src[s.Start:s.End], langs})
				joined.WriteString(c.src[s.Start:s.End])
			}
			if !reflect.DeepEqual(have, c.want) {
				t.Fatalf("got  %#v\nwant %#v", have, c.want)
			}
			if joined.String() != c.src {
				t.Fatal("sections do not cover the source exactly")
			}
		})
	}
}

func FuzzParseMarkdown(f *testing.F) {
	f.Add("# a\n```go\nx\n```\nb\n===\n")
	f.Add("---\n---\n\x00\xff# x")
	f.Fuzz(func(t *testing.T, src string) {
		pos := 0
		for _, s := range ParseMarkdown(src) {
			if s.Start != pos || s.End <= s.Start || s.End > len(src) {
				t.Fatalf("section %d..%d after %d", s.Start, s.End, pos)
			}
			pos = s.End
		}
		if pos != len(src) {
			t.Fatalf("covered %d of %d bytes", pos, len(src))
		}
	})
}

// Every block is handed to the one section that contains it.
func TestBlocksBelongToTheirSection(t *testing.T) {
	src := "```a\nx\n```\n# One\n```b\ny\n```\ntext\n~~~c\nz\n~~~\n## Two\nno code\n# Three\n```d\nunclosed\n# not a heading\n"
	var got []string
	for _, s := range ParseMarkdown(src) {
		for _, b := range s.Blocks {
			if b.Start < s.Start || b.End > s.End {
				t.Fatalf("block %q at %d-%d is outside section %q at %d-%d", b.Lang, b.Start, b.End, s.Path(), s.Start, s.End)
			}
			got = append(got, s.Path()+":"+b.Lang)
		}
	}
	want := []string{":a", "One:b", "One:c", "Three:d"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// A file cannot make parsing quadratic: many sections with many code blocks
// are handled in one pass.
func TestParseMarkdownIsLinear(t *testing.T) {
	src := strings.Repeat("```\n```\n#\n", 200000) // 2 MB, 200,000 blocks and sections
	start := time.Now()
	sections := ParseMarkdown(src)
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("parsing took %s", d)
	}
	blocks := 0
	for _, s := range sections {
		blocks += len(s.Blocks)
	}
	if blocks != 200000 {
		t.Fatalf("%d blocks", blocks)
	}
}

// A very long heading or language label is cut, so it cannot be copied in
// full into every chunk of its section.
func TestHeadingAndLanguageAreBounded(t *testing.T) {
	long := strings.Repeat("é", 100000)
	src := "# " + long + "\n\n## " + long + "\n\n### " + long + "\n\n```" + long + "\ncode\n```\n\n" + long + "\n====\n"
	for _, s := range ParseMarkdown(src) {
		if n := len([]rune(s.Path())); n > MaxHeadingPathChars {
			t.Fatalf("heading path has %d characters", n)
		}
		for _, title := range s.HeadingPath {
			if n := len([]rune(title)); n > MaxHeadingChars {
				t.Fatalf("heading title has %d characters", n)
			}
		}
		for _, b := range s.Blocks {
			if n := len([]rune(b.Lang)); n > MaxLangChars {
				t.Fatalf("language label has %d characters", n)
			}
		}
	}
}

// Task 2.8: the parser stops at the first heading past the limit and says
// so; at the limit it returns exactly what ParseMarkdown returns. Setext
// headings and headings inside a fence count the same way as in parsing.
func TestParseMarkdownLimit(t *testing.T) {
	src := "intro\n# a\ntext\nB\n---\n```\n# not a heading\n```\n## c\n"
	all := ParseMarkdown(src)
	for _, c := range []struct {
		max  int
		more bool
	}{{-1, false}, {3, false}, {10, false}, {2, true}, {0, true}} {
		got, more := ParseMarkdownLimit(src, c.max)
		if more != c.more {
			t.Fatalf("max %d: more = %v", c.max, more)
		}
		if more && got != nil {
			t.Fatalf("max %d: stopped early but returned %d sections", c.max, len(got))
		}
		if !more && !reflect.DeepEqual(got, all) {
			t.Fatalf("max %d: %+v, want %+v", c.max, got, all)
		}
	}
	if _, more := ParseMarkdownLimit("no headings at all\n", 0); more {
		t.Fatal("a file with no heading stopped early")
	}
}

// The parser's records are bounded by the limits: a file past the code block
// limit is refused, and each section's blocks are a part of one list that an
// append to one section cannot write into the next.
func TestParseMarkdownLimits(t *testing.T) {
	src := "# A\n```go\na\n```\n```py\nb\n```\n# B\n```rs\nc\n```\ntext\n```sh\nunclosed\n"
	want := ParseMarkdown(src)
	for max := -1; max <= 5; max++ {
		got, moreHeadings, moreBlocks := ParseMarkdownLimits(src, -1, max)
		over := max >= 0 && max < 4
		if moreHeadings || moreBlocks != over {
			t.Fatalf("max %d: more headings %v, more blocks %v", max, moreHeadings, moreBlocks)
		}
		if over && got != nil {
			t.Fatalf("max %d: refused but returned sections", max)
		}
		if !over && !reflect.DeepEqual(got, want) {
			t.Fatalf("max %d: sections differ from ParseMarkdown", max)
		}
	}
	// The unclosed block at the end counts.
	if _, _, more := ParseMarkdownLimits("```a\nx\n```\n```b\nunclosed", -1, 1); !more {
		t.Fatal("the unclosed block was not counted")
	}
	// The heading limit is still reported as itself.
	if _, moreHeadings, moreBlocks := ParseMarkdownLimits(src, 1, 0); !moreHeadings && !moreBlocks {
		t.Fatal("no limit reported")
	}
	if len(want) != 2 || len(want[0].Blocks) != 2 || len(want[1].Blocks) != 2 {
		t.Fatalf("sections %+v", want)
	}
	next := want[1].Blocks[0]
	_ = append(want[0].Blocks, CodeBlock{Lang: "clobber"})
	if want[1].Blocks[0] != next {
		t.Fatal("an append to one section's blocks wrote into the next section's")
	}
	// A section without blocks has none, not an empty list.
	if s := ParseMarkdown("# A\ntext\n"); s[0].Blocks != nil {
		t.Fatalf("blocks %v", s[0].Blocks)
	}
}

// The sections, their heading paths, and the blocks are allocated at their
// final size: parsing a file of many sections allocates a small multiple of
// what it returns, and nothing by the size of the text.
func TestParseMarkdownAllocation(t *testing.T) {
	const sections = 20_000
	src := "# a\n## b\n" + strings.Repeat("### x\n```go\n```\n"+strings.Repeat("words ", 50)+"\n", sections)
	var got []Section
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	got = ParseMarkdown(src)
	runtime.ReadMemStats(&after)
	if len(got) != sections+2 {
		t.Fatalf("%d sections", len(got))
	}
	total := after.TotalAlloc - before.TotalAlloc
	t.Logf("%d bytes of text, %d sections, allocated %d bytes (%d per section)", len(src), len(got), total, total/sections)
	// A section, its path of three titles, a heading, and a block, with the
	// growth of the two lists that are not known in advance: under 600 bytes.
	if total > 600*sections {
		t.Fatalf("parsing %d sections allocated %d bytes", sections, total)
	}
}

// A clipped heading path is a copy of what is kept. As a part of the joined
// string it would keep the whole of it in memory, several times what it
// shows.
func TestClippedPathHoldsOnlyItself(t *testing.T) {
	title := strings.Repeat("\U0001F600", MaxHeadingChars)
	long := Section{HeadingPath: []string{title, title, title, title, title, "x"}}
	short := Section{HeadingPath: []string{"Pricing", "Floor"}}
	if got := short.Path(); got != "Pricing / Floor" {
		t.Fatalf("path %q", got)
	}
	var path string
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	paths := make([]string, 2000)
	for i := range paths {
		paths[i] = long.Path()
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	path = paths[0]
	if n := len([]rune(path)); n != MaxHeadingPathChars || len(path) > 4*MaxHeadingPathChars {
		t.Fatalf("%d characters in %d bytes", n, len(path))
	}
	held := (int64(after.HeapAlloc) - int64(before.HeapAlloc)) / int64(len(paths))
	t.Logf("a path of %d bytes holds %d", len(path), held)
	// The path, rounded up by the allocator, and its place in the list.
	if held > int64(len(path)+len(path)/8+16+16) {
		t.Fatalf("a path of %d bytes holds %d bytes", len(path), held)
	}
	runtime.KeepAlive(paths)
	if ParseMarkdown("") != nil {
		t.Fatal("no text gives a list, not nil")
	}
}
