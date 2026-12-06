package mail

import (
	"testing"

	"github.com/emersion/go-imap/v2"
)

func uidSet(t *testing.T, ranges ...[2]uint32) imap.UIDSet {
	t.Helper()
	var s imap.UIDSet
	for _, r := range ranges {
		s = append(s, imap.UIDRange{Start: imap.UID(r[0]), Stop: imap.UID(r[1])})
	}
	return s
}
