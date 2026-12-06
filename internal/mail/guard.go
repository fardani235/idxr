package mail

import (
	"fmt"
	"net"
	"regexp"
	"sync"
	"time"
)

// Limits on the shape of what the server sends, enforced on the connection
// before the IMAP library parses it. The library parses a BODYSTRUCTURE by
// recursion without a depth limit and buffers strings without a size limit,
// so a hostile server could otherwise crash the process with a stack
// overflow or make it hold any amount of memory.
const (
	// maxNesting is the deepest parenthesis nesting accepted in one
	// response. A real structure of maxDepth MIME levels needs far less.
	maxNesting = 256
	// maxResponseBytes is the most one response may hold, literals
	// included. The largest legitimate one carries a PDF part.
	maxResponseBytes = 128 << 20
	// maxListsPerResponse is the most parenthesized lists one response may
	// hold. A flat BODYSTRUCTURE can be wide without being deep: a small
	// structure of a million leaves fits under the byte limit and would be
	// parsed into a tree far larger than it. A message with MaxParts leaves
	// has about two lists per leaf, so four times that leaves room for the
	// wrappers and is still far below a hostile width.
	maxListsPerResponse = 4*MaxParts + 64
)

// guardConn is the connection to the server. Every read and write has a
// deadline, so a stalled server is a timeout and not a hang, and every byte
// read passes through a responseGuard.
type guardConn struct {
	net.Conn
	mu    sync.Mutex
	guard responseGuard
}

func (c *guardConn) Read(p []byte) (int, error) {
	c.Conn.SetReadDeadline(time.Now().Add(ioTimeout))
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.mu.Lock()
		gerr := c.guard.scan(p[:n])
		c.mu.Unlock()
		if gerr != nil {
			c.Conn.Close()
			return 0, gerr
		}
	}
	return n, err
}

func (c *guardConn) Write(p []byte) (int, error) {
	c.Conn.SetWriteDeadline(time.Now().Add(ioTimeout))
	return c.Conn.Write(p)
}

// violation is the limit the server broke, or nil.
func (c *guardConn) violation() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.guard.err
}

// The states of the scanner.
const (
	scanNormal = iota
	scanQuoted
	scanQuotedEscape
	scanLiteralSize
	scanLiteralCR
	scanLiteralLF
	scanLiteralBody
)

// responseGuard follows the IMAP response syntax just far enough to measure
// it: it skips quoted strings and literals, counts parentheses, and counts
// the bytes of each response. A response ends at a line break outside a
// literal.
//
// The guard must never skip bytes the library parses as structure, or a
// nested structure could hide in what the guard took for a literal. So a
// literal is accepted only in the responses that carry one in this client's
// use, FETCH, LIST, LSUB, and STATUS, and a literal anywhere else, where the
// library may read the same bytes as text, ends the connection.
type responseGuard struct {
	// line is the start of the current response, to tell its kind.
	line     []byte
	allowed  bool // the literal being read is in a response that may carry one
	state    int
	depth    int
	lists    int
	bytes    int64
	literal  int64
	digits   int
	err      error
	maxDepth int
	maxLists int
	maxBytes int64
}

// lineLength is how much of a response's start is kept to tell its kind.
const lineLength = 32

// literalLine says a response may carry a literal: it is an untagged FETCH,
// LIST, LSUB, or STATUS response.
var literalLine = regexp.MustCompile(`(?i)^\* (?:[0-9]+ FETCH|LIST|LSUB|STATUS) `)

func (g *responseGuard) endLine() {
	g.state, g.depth, g.lists, g.bytes, g.line = scanNormal, 0, 0, 0, g.line[:0]
}

func (g *responseGuard) limits() (int, int64) {
	d, b := g.maxDepth, g.maxBytes
	if d == 0 {
		d = maxNesting
	}
	if b == 0 {
		b = maxResponseBytes
	}
	return d, b
}

// listLimit is the most lists one response may hold.
func (g *responseGuard) listLimit() int {
	if g.maxLists > 0 {
		return g.maxLists
	}
	return maxListsPerResponse
}

// scan reads the next bytes of the stream and returns an error once a limit
// is broken. After an error every call returns it.
func (g *responseGuard) scan(p []byte) error {
	if g.err != nil {
		return g.err
	}
	maxDepth, maxBytes := g.limits()
	maxLists := g.listLimit()
	for i := 0; i < len(p); i++ {
		if g.state == scanLiteralBody {
			n := int64(len(p) - i)
			if n > g.literal {
				n = g.literal
			}
			g.literal -= n
			g.bytes += n
			i += int(n) - 1
			if g.literal == 0 {
				g.state = scanNormal
			}
			if g.bytes > maxBytes {
				return g.fail(fmt.Sprintf("a response is larger than %d MiB", maxBytes>>20))
			}
			continue
		}
		b := p[i]
		g.bytes++
		if g.bytes > maxBytes {
			return g.fail(fmt.Sprintf("a response is larger than %d MiB", maxBytes>>20))
		}
		if len(g.line) < lineLength && b != '\n' && (g.state == scanNormal || g.state == scanQuoted || g.state == scanQuotedEscape) {
			g.line = append(g.line, b)
		}
		switch g.state {
		case scanNormal:
			switch b {
			case '(':
				g.depth++
				g.lists++
				if g.lists > maxLists {
					return g.fail(fmt.Sprintf("a response holds more than %d lists", maxLists))
				}
				if g.depth > maxDepth {
					return g.fail(fmt.Sprintf("a response is nested more than %d levels deep", maxDepth))
				}
			case ')':
				if g.depth > 0 {
					g.depth--
				}
			case '"':
				g.state = scanQuoted
			case '{':
				g.state, g.literal, g.digits = scanLiteralSize, 0, 0
				g.allowed = literalLine.Match(g.line)
			case '\n':
				g.endLine()
			}
		case scanQuoted:
			switch b {
			case '\\':
				g.state = scanQuotedEscape
			case '"':
				g.state = scanNormal
			case '\n':
				g.endLine()
			}
		case scanQuotedEscape:
			g.state = scanQuoted
		case scanLiteralSize:
			switch {
			case b >= '0' && b <= '9' && g.digits < 18:
				g.literal = g.literal*10 + int64(b-'0')
				g.digits++
			case b == '+' && g.digits > 0:
			case b == '}' && g.digits > 0:
				g.state = scanLiteralCR
			default:
				g.state = scanNormal
				i--
				g.bytes--
			}
		case scanLiteralCR:
			if b == '\r' {
				g.state = scanLiteralLF
			} else {
				g.state = scanNormal
				i--
				g.bytes--
			}
		case scanLiteralLF:
			if b != '\n' {
				g.state = scanNormal
				i--
				g.bytes--
				continue
			}
			if !g.allowed {
				return g.fail("the server sent a literal in a response that has none")
			}
			if g.literal > maxBytes {
				return g.fail(fmt.Sprintf("the server announced a literal of %d bytes", g.literal))
			}
			g.state = scanNormal
			if g.literal > 0 {
				g.state = scanLiteralBody
			}
		}
	}
	return nil
}

func (g *responseGuard) fail(text string) error {
	g.err = &ProtocolError{Text: text}
	return g.err
}
