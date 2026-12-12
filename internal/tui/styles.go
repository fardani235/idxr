// Package tui is the terminal interface: the setup screen, the indexing
// progress view, the chat transcript with its citation rail, and the source
// view.
package tui

import (
	"image/color"
	"os"
	"path/filepath"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"idxr/internal/safetext"
)

// theme holds the styles for one background.
type theme struct {
	dark    bool
	title   lipgloss.Style
	accent  lipgloss.Style
	dim     lipgloss.Style
	warn    lipgloss.Style
	fail    lipgloss.Style
	good    lipgloss.Style
	mark    lipgloss.Style // the bar beside a cited line
	marked  lipgloss.Style // the text of a cited line
	cursor  lipgloss.Style // the selected row of a list
	status  lipgloss.Style
	command lipgloss.Style // a command the user should run
	// inputBg and questionBg are the blocks behind the question field and the
	// submitted question. They differ so the two are told apart.
	inputBg    lipgloss.Style
	questionBg lipgloss.Style
	// marker is the bar beside a question. fade is the newest answer's
	// marker frame by frame: the accent colour first, the marker's own
	// colour last.
	marker lipgloss.Style
	fade   [fadeFrames]lipgloss.Style
}

func newTheme(dark bool) theme {
	col := func(d, l string) color.Color {
		if dark {
			return lipgloss.Color(d)
		}
		return lipgloss.Color(l)
	}
	pick := func(d, l string) lipgloss.Style {
		return lipgloss.NewStyle().Foreground(col(d, l))
	}
	input, question := col("236", "254"), col("238", "252")
	return theme{
		dark:       dark,
		title:      pick("255", "232").Bold(true),
		accent:     pick("75", "26").Bold(true),
		dim:        pick("245", "243"),
		warn:       pick("214", "130"),
		fail:       pick("203", "160"),
		good:       pick("78", "28"),
		mark:       pick("214", "130").Bold(true),
		marked:     pick("230", "235"),
		cursor:     pick("75", "26").Bold(true),
		status:     pick("250", "238").Reverse(true),
		command:    pick("222", "94").Bold(true),
		inputBg:    lipgloss.NewStyle().Background(input),
		questionBg: lipgloss.NewStyle().Background(question),
		marker:     pick("67", "60").Background(question).Bold(true),
		fade: [fadeFrames]lipgloss.Style{
			pick("75", "26").Background(question).Bold(true), // the accent
			pick("74", "25").Background(question).Bold(true),
			pick("68", "24").Background(question).Bold(true),
			pick("67", "60").Background(question).Bold(true), // the marker
		},
	}
}

// width is the display width of s, ignoring escape sequences.
func width(s string) int { return ansi.StringWidth(s) }

// fit makes s exactly w columns wide: cut with an ellipsis or padded.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if width(s) > w {
		s = ansi.Truncate(s, w, "…")
	}
	if pad := w - width(s); pad > 0 {
		s += strings.Repeat(" ", pad)
	}
	return s
}

// wrap breaks text into lines of at most w columns. Words longer than a line
// are split, so nothing is cut off. A line that word wrapping leaves too wide,
// such as one that is mostly indentation, is broken at the width.
func wrap(text string, w int) []string {
	if w < 1 {
		w = 1
	}
	text = strings.ReplaceAll(text, "\t", "    ")
	var out []string
	for _, line := range strings.Split(ansi.Wrap(text, w, ""), "\n") {
		if width(line) > w {
			out = append(out, strings.Split(ansi.Hardwrap(line, w, true), "\n")...)
			continue
		}
		out = append(out, line)
	}
	return out
}

// hardwrap breaks an already styled line that is wider than w, keeping its
// styles. It is used for rendered code, which must wrap and never be cut.
func hardwrap(line string, w int) []string {
	if w < 1 || width(line) <= w {
		return []string{line}
	}
	return strings.Split(ansi.Hardwrap(line, w, true), "\n")
}

// elideMiddle shortens s to at most max columns by replacing its middle with
// an ellipsis. The end is favoured, because a path's file name is the part a
// reader needs. Widths are display columns, so a name in wide characters is
// measured by the space it takes, not by its character count.
func elideMiddle(s string, max int) string {
	if max <= 0 {
		return ""
	}
	total := width(s)
	if total <= max {
		return s
	}
	if max <= 3 {
		return fitColumns(ansi.TruncateLeft(s, total-max, ""), max)
	}
	keep := max - 1 // one column for the ellipsis
	head := keep / 3
	tail := keep - head
	out := ansi.Truncate(s, head, "") + "…" + ansi.TruncateLeft(s, total-tail, "")
	return fitColumns(out, max)
}

// fitColumns cuts s from the right until it is at most max columns. Cutting
// at a column that falls inside a wide character can leave a string one
// column too wide or too narrow; this settles it.
func fitColumns(s string, max int) string {
	for width(s) > max {
		r := []rune(s)
		if len(r) == 0 {
			return ""
		}
		s = string(r[:len(r)-1])
	}
	return s
}

// indent prefixes every line.
func indent(lines []string, prefix string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = prefix + l
	}
	return out
}

// displayPath cleans a path for the screen and shortens the home directory.
func displayPath(p string) string {
	p = safetext.Line(p)
	if home, err := os.UserHomeDir(); err == nil && home != "" && home != string(filepath.Separator) {
		if p == home {
			return "~"
		}
		if strings.HasPrefix(p, home+string(filepath.Separator)) {
			return "~" + p[len(home):]
		}
	}
	return p
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return itoa(n) + " " + many
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// stripANSI removes escape sequences.
func stripANSI(s string) string { return ansi.Strip(s) }

// elideEnd cuts s to at most max columns without adding a mark.
func elideEnd(s string, max int) string {
	if max <= 0 {
		return ""
	}
	return ansi.Truncate(s, max, "")
}
