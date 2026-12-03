package doctor

import (
	"fmt"
	"io"
	"strings"

	"idxr/internal/safetext"
)

// Summary counts the statuses: "6 ok, 1 warn, 1 fail, 1 skip".
func (r Report) Summary() string {
	return fmt.Sprintf("%d ok, %d warn, %d fail, %d skip", r.Count(OK), r.Count(Warn), r.Count(Fail), r.Count(Skip))
}

// Failure says how many checks failed, or "" when none did.
func (r Report) Failure() string {
	switch n := r.Count(Fail); n {
	case 0:
		return ""
	case 1:
		return "1 check failed"
	default:
		return fmt.Sprintf("%d checks failed", n)
	}
}

// WriteText writes the report for a person: one line per check with its
// status, name, and detail, the hint on a line of its own below it, and the
// summary last. Every value is cleaned of what a terminal would act on and
// kept on one line.
func (r Report) WriteText(w io.Writer) error {
	width := len("hint")
	for _, c := range r.Checks {
		width = max(width, len(c.Name))
	}
	var b strings.Builder
	for _, c := range r.Checks {
		fmt.Fprintf(&b, "%-4s  %-*s  %s\n", safetext.Line(string(c.Status)), width, safetext.Line(c.Name), safetext.Line(c.Detail))
		if c.Hint != "" {
			fmt.Fprintf(&b, "%-4s  %-*s  %s\n", "", width, "hint", safetext.Line(c.Hint))
		}
	}
	b.WriteString(r.Summary() + "\n")
	_, err := io.WriteString(w, b.String())
	return err
}
