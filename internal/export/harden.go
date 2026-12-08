package export

import (
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	gtext "github.com/yuin/goldmark/text"
)

// An answer and a passage are Markdown written by a model and by a note,
// and an export is read in a viewer that renders it. Three things in such
// text act beyond their own words, and are taken out here:
//
//   - a tag or a comment: raw HTML can hide or restyle what follows it, and
//     runs in some viewers;
//   - an image: a viewer fetches it, which tells a server that the file was
//     opened, and can carry note text away in its address;
//   - a link reference definition: it turns the citation labels, anywhere in
//     the file, into links to an address of its choosing.
//
// Each is made literal text with a character reference, which renders as the
// character and nothing more. Code is left alone: what is inside a code
// block or a code span is already literal.

// md reads Markdown the way the common viewers do.
var md = goldmark.New(goldmark.WithExtensions(extension.GFM)).Parser()

// maxDepth is the deepest nesting of quotes and lists a text may have and
// still be parsed; maxRounds bounds the rewriting of one text.
const (
	maxDepth  = 64
	maxRounds = 8
	// The largest text that is parsed, and the bound on its length times
	// its count of link openings and definitions; a text past either is not
	// parsed.
	maxParseBytes = 2 << 20
	maxLinkWork   = 32 << 20
)

// parseable reports whether text is safe to give to the parser, in depth and
// in time: the parser walks nested quotes and lists by recursion, so a text
// nested deeper than any real one is not parsed, and neither is one that
// would take it too long.
func parseable(text string) bool {
	// The parser looks ahead from each "](" for the end of a link, and keeps
	// every "]:" definition in a list it searches; either costs the square
	// of the text in one made of nothing else.
	if len(text) > maxParseBytes || len(text)*(strings.Count(text, "](")+strings.Count(text, "]:")+1) > maxLinkWork {
		return false
	}
	for _, line := range strings.Split(text, "\n") {
		depth := 0
		for i := 0; i < len(line); i++ {
			switch c := line[i]; {
			case c == ' ' || c == '\t':
			case c == '>':
				depth++
			case (c == '-' || c == '*' || c == '+' || c == '.' || c == ')') && i+1 < len(line) && (line[i+1] == ' ' || line[i+1] == '\t'):
				depth++
			case c >= '0' && c <= '9':
			default:
				i = len(line)
			}
			if depth > maxDepth {
				return false
			}
		}
	}
	return true
}

// codeMask marks the bytes of src that are inside a code block or a code
// span, and reports whether src defines a link reference.
func codeMask(src []byte) (code []bool, defines bool) {
	ctx := parser.NewContext()
	doc := md.Parse(gtext.NewReader(src), parser.WithContext(ctx))
	code = make([]bool, len(src))
	mark := func(start, stop int) {
		for i := max(start, 0); i < stop && i < len(code); i++ {
			code[i] = true
		}
	}
	ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.FencedCodeBlock, *ast.CodeBlock:
			lines := n.Lines()
			for i := 0; i < lines.Len(); i++ {
				seg := lines.At(i)
				mark(seg.Start, seg.Stop)
			}
		case *ast.CodeSpan:
			for c := n.FirstChild(); c != nil; c = c.NextSibling() {
				if t, ok := c.(*ast.Text); ok {
					mark(t.Segment.Start, t.Segment.Stop)
				}
			}
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	return code, len(ctx.References()) > 0
}

// lineStart matches the start of a line up to its first character that is
// not indentation or the mark of a quote or a list item.
var lineStart = regexp.MustCompile(`(?m)^[ \t]*(?:(?:>|[-*+]|[0-9]{1,9}[.)])[ \t]*)*`)

// rewrite makes the active characters of src that are outside code literal.
// brackets says to do the same for a bracket that starts a line, which is
// where a link reference definition starts. A nil code treats nothing as
// code.
func rewrite(src []byte, code []bool, brackets bool) []byte {
	inCode := func(i int) bool { return code != nil && code[i] }
	starts := map[int]bool{}
	if brackets {
		for _, loc := range lineStart.FindAllIndex(src, -1) {
			starts[loc[1]] = true
		}
	}
	out := make([]byte, 0, len(src)+16)
	for i := 0; i < len(src); i++ {
		c := src[i]
		next := byte(0)
		if i+1 < len(src) {
			next = src[i+1]
		}
		switch {
		case inCode(i):
			out = append(out, c)
		case c == '<' && (next == '/' || next == '!' || next == '?' || next >= 'a' && next <= 'z' || next >= 'A' && next <= 'Z'):
			out = append(out, "&lt;"...)
		case c == '!' && next == '[':
			out = append(out, "&#33;"...)
		case c == '[' && starts[i]:
			out = append(out, "&#91;"...)
		default:
			out = append(out, c)
		}
	}
	return out
}

// neutral returns text with its tags, images, and link reference
// definitions made literal, and its code untouched.
//
// What is code is decided by parsing, and making a character literal can
// change what is code after it, so the text is parsed again until nothing
// more changes. A text that does not settle, or that is nested too deeply to
// parse, is rewritten without regard to code: every such character in it
// becomes literal.
func neutral(text string) string {
	src := []byte(text)
	if !parseable(text) {
		return string(rewrite(src, nil, true))
	}
	for round := 0; round < maxRounds; round++ {
		code, defines := codeMask(src)
		out := rewrite(src, code, defines)
		if len(out) == len(src) {
			return string(src)
		}
		src = out
	}
	return string(rewrite(src, nil, true))
}

// closed returns answer with a closing fence added when the answer ends
// inside a code block of its own, so that what follows the answer in the
// file is not read as code.
func closed(answer string) string {
	if !parseable(answer) || follows(answer) {
		return answer
	}
	for _, mark := range []string{"`", "~"} {
		longest, run := 0, 0
		for i := 0; i < len(answer); i++ {
			if answer[i] == mark[0] {
				run++
				longest = max(longest, run)
			} else {
				run = 0
			}
		}
		if fenced := answer + "\n" + strings.Repeat(mark, max(longest, 3)); follows(fenced) {
			return fenced
		}
	}
	return answer
}

// follows reports whether a rule written after text is read as a rule: the
// text has ended, and nothing of it is still open.
func follows(text string) bool {
	doc := md.Parse(gtext.NewReader([]byte(text + "\n\n---\n")))
	_, ok := doc.LastChild().(*ast.ThematicBreak)
	return ok
}

// sound reports whether a finished export reads back as it was written: it
// ends with a rule, the heading of the sources, and a list of exactly
// sources items, each starting with its label as text; and nothing in it is
// a tag, an image, or a link reference definition.
func sound(doc string, sources int) bool {
	if !parseable(doc) {
		return false
	}
	src := []byte(doc)
	ctx := parser.NewContext()
	root := md.Parse(gtext.NewReader(src), parser.WithContext(ctx))
	if len(ctx.References()) > 0 {
		return false
	}
	list, ok := root.LastChild().(*ast.List)
	if !ok || list.ChildCount() != sources {
		return false
	}
	heading, ok := list.PreviousSibling().(*ast.Heading)
	if !ok || heading.Level != 2 || string(nodeText(heading, src)) != sourcesHeading {
		return false
	}
	if _, ok := heading.PreviousSibling().(*ast.ThematicBreak); !ok {
		return false
	}
	for item := list.FirstChild(); item != nil; item = item.NextSibling() {
		first := item.FirstChild()
		if first == nil || first.FirstChild() == nil {
			return false
		}
		label, ok := first.FirstChild().(*ast.Text)
		if !ok || !strings.HasPrefix(string(label.Segment.Value(src)), "[") {
			return false
		}
		// The item holds the reference and the quote, and nothing else.
		if _, ok := item.LastChild().(*ast.Blockquote); !ok || item.ChildCount() != 2 {
			return false
		}
	}
	clean := true
	ast.Walk(root, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		switch n.(type) {
		case *ast.RawHTML, *ast.HTMLBlock, *ast.Image:
			clean = false
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	return clean
}

// nodeText is the text of the inline children of n.
func nodeText(n ast.Node, src []byte) []byte {
	var out []byte
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if t, ok := c.(*ast.Text); ok {
			out = append(out, t.Segment.Value(src)...)
		} else {
			out = append(out, nodeText(c, src)...)
		}
	}
	return out
}
