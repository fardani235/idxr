package conversation

import (
	"fmt"
	"strings"
	"time"

	"idxr/internal/export"
	"idxr/internal/locator"
)

// Markdown is a conversation as one Markdown file: a title with the
// workspace and the time, then each whole answer in the form of a saved
// answer, and a last line that names the exchanges left out because they
// are partial or not written answers.
//
// Each exchange is written, and checked, by export.Markdown on its own, so
// what holds for a saved answer holds for each one here: an answer cannot
// hide, replace, or relabel its source list. A source is its reference line;
// the passage is not stored, so there is no quote. The times are written in
// loc.
func Markdown(s Session, exs []Exchange, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	var b strings.Builder
	name := s.Workspace
	if strings.TrimSpace(name) == "" {
		name = "(no workspace)"
	}
	fmt.Fprintf(&b, "# Conversation in %s, %s\n\n", export.Plain(name), s.Created.In(loc).Format("2006-01-02 15:04"))
	var left []string
	for i, e := range exs {
		if !e.Whole() {
			left = append(left, fmt.Sprintf("%d (%s)", i+1, leftOutReason(e)))
			continue
		}
		answer := export.Answer{Question: e.Question, Answer: e.Answer}
		for _, c := range e.Citations {
			answer.Sources = append(answer.Sources, export.Source{Number: c.Number, Path: c.Path, Locator: c.Locator(), Heading: locator.Beside(c.Kind, c.Heading)})
		}
		b.WriteString(export.Markdown(answer))
		b.WriteString("\n")
	}
	if len(left) > 0 {
		// After the last answer and its sources, and after a rule: the line
		// is the file's own, not part of an answer.
		noun := "exchange"
		if len(left) > 1 {
			noun = "exchanges"
		}
		fmt.Fprintf(&b, "---\n\nLeft out of %d: %s %s. Only a whole answer written by a model is exported.\n",
			len(exs), noun, strings.Join(left, ", "))
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// leftOutReason is why an exchange is not exported, in a word or two.
func leftOutReason(e Exchange) string {
	switch {
	case e.Body == Prose && e.Partial:
		return "partial"
	case e.Body == Prose:
		return "empty"
	case e.Body == Passages:
		return "passages, no written answer"
	case e.Body == NoRoom:
		return "no room in the model's window"
	case e.Body == Refused:
		return "not asked"
	}
	return "nothing found"
}
