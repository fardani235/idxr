package mail

import (
	"context"
	"crypto/tls"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// TestLiveIMAP syncs a real Gmail account read-only. It is opt-in and not
// part of the default suite, because it needs an account and its app
// password: set IDXR_LIVE_IMAP=1, IDXR_MAIL_ADDRESS, and IDXR_MAIL_PASSWORD.
// It syncs the mail of the last three days into a temporary folder, checks
// that a second run fetches nothing, and checks that the account's unread
// count did not change.
func TestLiveIMAP(t *testing.T) {
	if os.Getenv("IDXR_LIVE_IMAP") != "1" {
		t.Skip("set IDXR_LIVE_IMAP=1, IDXR_MAIL_ADDRESS, and IDXR_MAIL_PASSWORD to test against a real Gmail account")
	}
	address, password := os.Getenv("IDXR_MAIL_ADDRESS"), os.Getenv("IDXR_MAIL_PASSWORD")
	if address == "" || password == "" {
		t.Fatal("IDXR_MAIL_ADDRESS and IDXR_MAIL_PASSWORD are needed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	src := NewIMAP(IMAPOptions{Username: address, Password: password})
	box, err := src.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	src.Close()
	unread := func() uint32 {
		c, err := imapclient.DialTLS(GmailAddress, &imapclient.Options{TLSConfig: &tls.Config{ServerName: "imap.gmail.com"}})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if err := c.Login(address, password).Wait(); err != nil {
			t.Fatal(err)
		}
		data, err := c.Status(box.Name, &imap.StatusOptions{NumUnseen: true}).Wait()
		if err != nil || data.NumUnseen == nil {
			t.Fatal(err)
		}
		return *data.NumUnseen
	}
	before := unread()

	folder := filepath.Join(t.TempDir(), "mail")
	since := time.Now().AddDate(0, 0, -3).Format("2006-01-02")
	opts := Options{Folder: folder, Address: address, Since: since,
		Source: NewIMAP(IMAPOptions{Username: address, Password: password})}
	res, err := Sync(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: %d fetched, %d skipped attachments, %d failed, bound %s", res.Mailbox, res.Fetched, res.Skipped, res.Failed, res.Bound)
	opts.Source = NewIMAP(IMAPOptions{Username: address, Password: password})
	again, err := Sync(ctx, opts)
	if err != nil || again.Fetched != 0 {
		t.Fatalf("the second run: %+v %v", again, err)
	}
	if after := unread(); after != before {
		t.Fatalf("the unread count changed from %d to %d", before, after)
	}
}
