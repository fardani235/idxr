package extract

import (
	"reflect"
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
