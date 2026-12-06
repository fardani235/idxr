// Package mail brings a mailbox into a local folder of Markdown and PDF files
// that idxr indexes like any other folder.
//
// The sync reads the mailbox and never changes it: the mailbox is opened
// read-only, bodies are fetched with BODY.PEEK so nothing is marked read, and
// no command that stores, copies, moves, or expunges is ever sent. Only the
// text part a message is read with and its PDF attachments are downloaded;
// every other attachment is counted from the message structure and left on
// the server. Nothing is sent anywhere else.
//
// Everything the server returns is untrusted: header and body text are
// cleaned of control characters before they are written, names that reach
// the file system are built from digits and a safe character set, every
// size is capped, and every file operation is confined to the mail folder.
package mail

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Mailbox is the mailbox a sync reads.
type Mailbox struct {
	// Name is the mailbox's name on the server, which may be localized.
	Name string
	// UIDValidity changes when the server renumbers the mailbox. The UIDs a
	// sync recorded mean nothing after a change.
	UIDValidity uint32
}

// Part is one leaf of a message's MIME structure, as the server describes it
// without sending it.
type Part struct {
	// Section is the IMAP part number, such as [1] or [2 1].
	Section []int
	// Type is the lower-case media type, such as "text/plain".
	Type string
	// Params are the content-type parameters, with lower-case names.
	Params map[string]string
	// Encoding is the lower-case content transfer encoding.
	Encoding string
	// Disposition is "inline", "attachment", or "".
	Disposition string
	// Filename is the name the sender gave, untrusted and unused in paths.
	Filename string
	// Size is the encoded size the server reports.
	Size int64
}

// Meta is what a sync reads about a message before it fetches a part.
type Meta struct {
	UID uint32
	// InternalDate is when the server received the message.
	InternalDate time.Time
	// Header is the raw header block, cut at MaxHeaderBytes.
	Header []byte
	// Parts are the leaves of the structure, in order.
	Parts []Part
	// Err says the structure could not be read; Parts is then empty.
	Err error
}

// Source is a read-only view of one mailbox. A sync opens it once, reads the
// UIDs, and fetches messages; it never asks it to change anything.
type Source interface {
	// Open connects, logs in, finds All Mail, and opens it read-only.
	Open(ctx context.Context) (Mailbox, error)
	// UIDs are every message in the mailbox, ascending.
	UIDs(ctx context.Context) ([]uint32, error)
	// UIDsSince are the messages the server received on day or later,
	// ascending. Only the date of day is used.
	UIDsSince(ctx context.Context, day time.Time) ([]uint32, error)
	// Meta reads the date, header, and structure of uids. A UID that is no
	// longer in the mailbox has no entry.
	Meta(ctx context.Context, uids []uint32) ([]Meta, error)
	// Part fetches the encoded bytes of one part, at most limit of them.
	// complete is false when the part is longer than limit.
	Part(ctx context.Context, uid uint32, section []int, limit int64) (data []byte, complete bool, err error)
	// Close ends the connection.
	Close() error
}

// Limits on what the server can make a sync hold or write.
const (
	// MaxHeaderBytes is the most of a header block that is read.
	MaxHeaderBytes = 256 << 10
	// MaxTextFetchBytes is the most of a text part that is fetched.
	MaxTextFetchBytes = 16 << 20
	// MaxBodyBytes is the most body text written to a message file.
	MaxBodyBytes = 2 << 20
	// MaxPDFBytes is the largest PDF attachment written.
	MaxPDFBytes = 64 << 20
	// MaxMessagePDFBytes is the most PDF bytes written for one message;
	// the PDFs past it are skipped as oversized.
	MaxMessagePDFBytes = 128 << 20
	// MaxHTMLBytes is the most of an HTML body that is converted.
	MaxHTMLBytes = 4 << 20
	// MaxParts is the most structure leaves rendered; the rest are counted
	// as skipped attachments.
	MaxParts = 1000
	// maxStructureParts is the most leaves a parsed structure may hold
	// before it is refused. It is four times the render limit, so a message
	// just over that limit still contributes its first leaves and the rest
	// are counted, while a wide hostile structure cannot grow the Part slice.
	maxStructureParts = 4 * MaxParts
	// MaxUIDs is the most messages a mailbox may report. It bounds the
	// memory a server's answer can take.
	MaxUIDs = 10_000_000
	// maxDepth is the deepest MIME nesting followed.
	maxDepth = 32
)

// AuthError says the server refused the address and password. Text is the
// server's reason, without the password.
type AuthError struct{ Text string }

func (e *AuthError) Error() string {
	if e.Text == "" {
		return "the server refused the address and app password"
	}
	return "the server refused the address and app password: " + e.Text
}

// ErrNoAllMail says the account offers no All Mail mailbox.
var ErrNoAllMail = errors.New(`the account has no All Mail mailbox: no mailbox is marked \All and there is no [Gmail]/All Mail`)

// ProtocolError says the server answered in a way the sync cannot use.
type ProtocolError struct{ Text string }

func (e *ProtocolError) Error() string { return "the mail server's answer cannot be used: " + e.Text }

// ResponseError says the server's answer to a command could not be parsed.
// It is not a network failure: the sync opens a new connection and retries a
// smaller batch, so one message the library cannot read does not stop the
// run.
type ResponseError struct{ Text string }

func (e *ResponseError) Error() string {
	return "the mail server's answer cannot be read: " + e.Text
}

// NetworkError says the connection failed or dropped.
type NetworkError struct{ Err error }

func (e *NetworkError) Error() string {
	return fmt.Sprintf("the connection to the mail server failed: %v", e.Err)
}
func (e *NetworkError) Unwrap() error { return e.Err }
