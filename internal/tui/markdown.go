package tui

import (
	"errors"
	"regexp"
	"strings"
	"time"

	"charm.land/glamour/v2"
	gansi "charm.land/glamour/v2/ansi"
	"charm.land/glamour/v2/styles"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	gtext "github.com/yuin/goldmark/text"

	"idxr/internal/llm"
	"idxr/internal/safetext"
)

// osc8 matches a terminal hyperlink sequence. Glamour wraps links in them;
// they are removed so that text written by a model can never become a
// clickable target. The address stays visible as plain text.
var osc8 = regexp.MustCompile("\x1b\\]8;[^\x07\x1b]*(?:\x07|\x1b\\\\)")

// markdown renders finished answers with Glamour, which highlights fenced
// code through Chroma. One renderer is kept per width.
type markdown struct {
	dark      bool
	renderers map[int]*glamour.TermRenderer
}

func (m *markdown) renderer(w int) (*glamour.TermRenderer, error) {
	if r, ok := m.renderers[w]; ok {
		return r, nil
	}
	cfg := styles.LightStyleConfig
	if m.dark {
		cfg = styles.DarkStyleConfig
	}
	// The transcript does its own indenting.
	zero := uint(0)
	cfg.Document.Margin = &zero
	cfg.Document.BlockPrefix, cfg.Document.BlockSuffix = "", ""
	cfg.CodeBlock.Margin = &zero
	r, err := glamour.NewTermRenderer(
		glamour.WithStyles(cfg),
		glamour.WithWordWrap(w),
		// Images are never loaded: not from disk and not from the network.
		// An image in an answer is shown as its text and address.
		glamour.WithImageProtocol(gansi.ImageProtocolNone),
	)
	if err != nil {
		return nil, err
	}
	if m.renderers == nil {
		m.renderers = map[int]*glamour.TermRenderer{}
	}
	m.renderers[w] = r
	return r, nil
}

// Limits on what is handed to the Markdown renderer. An answer is untrusted
// input, and the renderer's cost grows steeply with nesting: a hundred nested
// block quotes take gigabytes of memory to lay out. An answer past any limit
// is shown as plain wrapped text instead, which costs nothing and loses only
// the styling.
const (
	// maxRenderBytes bounds the answer text given to the renderer.
	maxRenderBytes = 128 << 10
	// maxContainerDepth bounds how deep block quotes and lists may nest.
	maxContainerDepth = 6
	// maxTreeDepth bounds the nesting of the whole document tree, which also
	// covers emphasis inside links inside emphasis.
	maxTreeDepth = 24
	// maxTreeNodes bounds the size of the document tree.
	maxTreeNodes = 50000
	// renderTimeout bounds one render. It is a second line of defence for an
	// input that is slow without being deep.
	renderTimeout = 3 * time.Second
)

// shallow is a linear scan that rejects text whose lines open more block
// containers than any ordinary answer does. It runs before the parser,
// because the parser itself slows down sharply on thousands of nested quotes.
// It counts, at the start of each line outside fenced code, the quote and
// list markers plus one level per two columns of indentation.
func shallow(text string) bool {
	const lexicalLimit = 2 * maxContainerDepth
	inFence := false
	for len(text) > 0 {
		line := text
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			line, text = text[:i], text[i+1:]
		} else {
			text = ""
		}
		trimmed := strings.TrimLeft(line, " ")
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		depth, spaces := 0, 0
		for i := 0; i < len(line) && depth+spaces/2 <= lexicalLimit; {
			c := line[i]
			switch {
			case c == ' ':
				spaces++
				i++
			case c == '\t':
				spaces += 4
				i++
			case c == '>':
				depth++
				i++
			case (c == '-' || c == '*' || c == '+') && i+1 < len(line) && (line[i+1] == ' ' || line[i+1] == '\t'):
				depth++
				i++
			case c >= '0' && c <= '9':
				j := i
				for j < len(line) && line[j] >= '0' && line[j] <= '9' {
					j++
				}
				if j < len(line) && (line[j] == '.' || line[j] == ')') {
					depth++
					i = j + 1
					continue
				}
				i = len(line)
			default:
				i = len(line)
			}
		}
		if depth+spaces/2 > lexicalLimit {
			return false
		}
	}
	return true
}

// structure parses Markdown the way the renderer will and reports whether
// its shape is within the limits.
var structure = goldmark.New(goldmark.WithExtensions(extension.GFM, extension.DefinitionList))

func renderable(text string) bool {
	if len(text) > maxRenderBytes || !shallow(text) {
		return false
	}
	doc := structure.Parser().Parse(gtext.NewReader([]byte(text)))
	nodes := 0
	var ok func(n ast.Node, depth, containers int) bool
	ok = func(n ast.Node, depth, containers int) bool {
		nodes++
		if depth > maxTreeDepth || nodes > maxTreeNodes {
			return false
		}
		switch n.Kind() {
		case ast.KindBlockquote, ast.KindList:
			containers++
			if containers > maxContainerDepth {
				return false
			}
		}
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			if !ok(c, depth+1, containers) {
				return false
			}
		}
		return true
	}
	return ok(doc, 0, 0)
}

// render turns answer text into styled lines no wider than w.
//
// The text is cleaned of control characters before it is rendered and again
// after: the renderer decodes character references such as "&#27;" into the
// very bytes that were removed, so its output is reduced to text and colour
// sequences before anything is drawn. A line that is still too wide, such as
// code without a space to break at, is wrapped and never cut.
func (m *markdown) render(text string, w int) []string {
	if w < 8 {
		w = 8
	}
	// Tabs become spaces: a tab's width depends on the terminal column, which
	// would break the width arithmetic below.
	text = strings.ReplaceAll(safetext.Display(text), "\t", "    ")
	out, ok := m.glamour(text, w)
	if !ok {
		return wrap(text, w)
	}
	// A character reference can also produce a tab; see above for why tabs go.
	out = strings.ReplaceAll(safetext.Styled(osc8.ReplaceAllString(out, "")), "\t", "    ")
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		line = trimRightStyled(line)
		lines = append(lines, hardwrap(line, w)...)
	}
	return trimBlank(lines)
}

// glamour runs the renderer under the limits. ok is false when the text is
// outside them, the renderer failed, or the work did not finish in time. The
// structure check and the render share one deadline, so the interface never
// waits longer than renderTimeout for an answer to be laid out.
func (m *markdown) glamour(text string, w int) (out string, ok bool) {
	if len(text) > maxRenderBytes || !shallow(text) {
		return "", false
	}
	r, err := m.renderer(w)
	if err != nil {
		return "", false
	}
	type result struct {
		out string
		err error
	}
	done := make(chan result, 1)
	go func() {
		defer func() {
			if recover() != nil {
				done <- result{err: errRenderPanic}
			}
		}()
		if !renderable(text) {
			done <- result{err: errNotRenderable}
			return
		}
		out, err := r.Render(llm.EmphasizeCitations(text))
		done <- result{out, err}
	}()
	select {
	case res := <-done:
		return res.out, res.err == nil
	case <-time.After(renderTimeout):
		// The abandoned work still holds this renderer; never reuse it.
		delete(m.renderers, w)
		return "", false
	}
}

var errNotRenderable = errors.New("the text is outside the rendering limits")

var errRenderPanic = errors.New("the renderer panicked")

// trailingPad matches the styled padding Glamour adds to the end of a line:
// spaces and colour sequences with no visible text after them.
var trailingPad = regexp.MustCompile("(?: |\x1b\\[[0-9;]*m)+$")

// trimRightStyled removes that padding and closes any style left open.
func trimRightStyled(line string) string {
	trimmed := trailingPad.ReplaceAllString(line, "")
	if trimmed != line && strings.Contains(trimmed, "\x1b[") {
		trimmed += "\x1b[m"
	}
	return trimmed
}

// trimBlank drops blank lines from both ends.
func trimBlank(lines []string) []string {
	blank := func(s string) bool { return strings.TrimSpace(stripANSI(s)) == "" }
	for len(lines) > 0 && blank(lines[0]) {
		lines = lines[1:]
	}
	for len(lines) > 0 && blank(lines[len(lines)-1]) {
		lines = lines[:len(lines)-1]
	}
	return lines
}
