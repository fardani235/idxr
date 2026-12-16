package session

import (
	"strconv"

	"idxr/internal/ask"
	"idxr/internal/safetext"
)

// RerankNote is the sentence for a re-ranking call that fell back, from the
// code the ask package reports. It is "" for no code. The sentences are fixed
// text: a code is not a message from the model or the network, and one this
// build does not know is shown shortened and escaped, never as it came.
func RerankNote(code string) string {
	const kept = " The passages keep the order the search gave them."
	switch code {
	case "":
		return ""
	case ask.RerankTimeout:
		return "Re-ranking took longer than its time limit." + kept
	case ask.RerankFailed:
		return "Re-ranking failed." + kept
	case ask.RerankUnreadable:
		return "Re-ranking returned no usable order." + kept
	}
	return "Re-ranking did not run (" + safetext.Truncate(safetext.Line(code), 40) + ")." + kept
}

// RerankCode is code when it is one of the codes a document may carry, and
// "" otherwise, so that nothing but the three codes reaches a document.
func RerankCode(code string) string {
	switch code {
	case ask.RerankTimeout, ask.RerankFailed, ask.RerankUnreadable:
		return code
	}
	return ""
}

// RedactionNote is the sentence that tells the reader secret values were
// replaced in what was sent to the chat model, from the number the ask
// package reports. It is "" when none was. The sentence is fixed text and
// the number: no value, path, or place is in it.
func RedactionNote(replaced int) string {
	const start = "Secret text was redacted before sending to the model: "
	const end = " replaced with [redacted]. Add a safe pattern to redaction.allow to keep it."
	switch {
	case replaced <= 0:
		return ""
	case replaced == 1:
		return start + "1 value" + end
	}
	return start + strconv.Itoa(replaced) + " values" + end
}
