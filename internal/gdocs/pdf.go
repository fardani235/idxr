package gdocs

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The PDF source keeps raw copies of the PDF files a person owns in Drive
// in a second managed folder, beside Google Docs, with its own state and
// lock. It shares the grant, the Drive client, the limits, and the rules
// of the Docs source; what differs is the file: the PDF bytes, unchanged,
// whose ownership is told by their SHA-256 and not by a header.

// PDFFolder is the name of the managed folder of the PDFs inside a
// workspace.
const PDFFolder = "Drive PDFs"

// The hidden files the PDF source keeps in the Drive PDFs folder. The
// indexer skips hidden entries, so it never reads them.
const (
	PDFStateFile     = ".idxr-drive-pdfs.db"
	pdfDamagedPrefix = ".idxr-drive-pdfs.db.damaged-"
	pdfLockName      = ".idxr-drive-pdfs.lock"
)

// pdfMime is the MIME type of a PDF file in Drive.
const pdfMime = "application/pdf"

const (
	// MaxPDFBytes is the largest PDF that is downloaded. It is the largest
	// PDF the indexer reads.
	MaxPDFBytes = 256 << 20
	// PDFTimeout bounds one PDF download, from the connection to the last
	// byte. A JSON answer keeps RequestTimeout.
	PDFTimeout = 15 * time.Minute
)

// pdfLimit is MaxPDFBytes; a test lowers it.
var pdfLimit int64 = MaxPDFBytes

// pdfListQuery selects the PDF files the user owns that are not trashed.
const pdfListQuery = "mimeType='" + pdfMime + "' and trashed=false and 'me' in owners"

// pdfListFields are the fields of a listing page of PDFs: those of the Docs
// listing, the size, and the MD5 Drive computed.
const pdfListFields = "nextPageToken,incompleteSearch,files(id,name,mimeType,modifiedTime,webViewLink,parents,trashed,ownedByMe,size,md5Checksum)"

var pdfListing = listKind{query: pdfListQuery, fields: pdfListFields, mime: pdfMime,
	one: "listed PDF has", many: "listed PDFs have", plural: "PDFs"}

// pdfGeneratedName is the form of every PDF file name: a slug, eight
// hexadecimal digits of the Drive ID's hash, and .pdf. Only such a name is
// ever written, renamed, or removed.
var pdfGeneratedName = regexp.MustCompile(`^([a-z0-9]+(?:-[a-z0-9]+)*)-([0-9a-f]{8})\.pdf$`)

// md5Form is the form of an MD5 as Drive gives it, in lower case.
var md5Form = regexp.MustCompile(`^[0-9a-f]{32}$`)

// pdfExtension is a ".pdf" at the end of a title, which the file name has
// already.
var pdfExtension = regexp.MustCompile(`(?i)\.pdf$`)

// pdfFileName is the name of the file of the PDF with this title and ID. A
// ".pdf" that ends the title is not repeated in the slug.
func pdfFileName(title, id string) string {
	return slug(pdfExtension.ReplaceAllString(title, "")) + "-" + idHash(id) + ".pdf"
}

// PDFFileName is the name of the file of the PDF with this title and
// Drive ID in the Drive PDFs folder.
func PDFFileName(title, id string) string { return pdfFileName(cleanTitle(title), id) }

// pdfToolEntry reports whether a hidden entry is one the PDF source keeps:
// the state, its journal, a damaged copy, the lock, or a temporary file.
func pdfToolEntry(name string) bool {
	switch {
	case name == PDFStateFile, name == PDFStateFile+"-journal", name == pdfLockName:
		return true
	case strings.HasPrefix(name, pdfDamagedPrefix), tempName.MatchString(name):
		return true
	}
	return false
}

// errPDFTooLarge says a PDF is over MaxPDFBytes.
var errPDFTooLarge = errors.New("the PDF is over the size ceiling of 256 MiB")

// driveSize is the size Drive gives for a file. ok is false when there is
// none that can be read as one.
func driveSize(f driveFile) (size int64, ok bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(f.Size), 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

// driveMD5 is the MD5 Drive gives for a file, in lower case, or "" when
// there is none of the form.
func driveMD5(f driveFile) string {
	m := strings.ToLower(strings.TrimSpace(f.MD5))
	if !md5Form.MatchString(m) {
		return ""
	}
	return m
}

// digest is what a PDF's bytes were measured to be.
type digest struct {
	Size   int64
	SHA256 string
	MD5    string
}

// hasher measures bytes as they pass. The SHA-256 is what says a file is
// the one this tool wrote; the MD5 is only compared with the checksum Drive
// gives, which is an MD5, and is never trusted alone for that.
type hasher struct {
	sha, md5 hash.Hash
	n        int64
}

func newHasher() *hasher { return &hasher{sha: sha256.New(), md5: md5.New()} }

func (h *hasher) Write(p []byte) (int, error) {
	h.sha.Write(p)
	h.md5.Write(p)
	h.n += int64(len(p))
	return len(p), nil
}

func (h *hasher) digest() digest {
	return digest{Size: h.n, SHA256: hex.EncodeToString(h.sha.Sum(nil)), MD5: hex.EncodeToString(h.md5.Sum(nil))}
}

// pdfDownloadTimeout is the timeout of one PDF download: the configured
// override when it is set, and PDFTimeout otherwise.
func pdfDownloadTimeout(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		return PDFTimeout
	}
	return timeout
}

// download reads the bytes of the file id into dst, at most limit bytes,
// and measures them. A longer answer is errPDFTooLarge; what was written
// to dst is then to be thrown away.
func (d *drive) download(ctx context.Context, client *http.Client, id string, dst io.Writer, limit int64) (digest, error) {
	var got digest
	err := d.request(ctx, client, "/files/"+url.PathEscape(id), url.Values{"alt": {"media"}}, func(body io.Reader) error {
		// An attempt that is sent again starts from nothing.
		if s, ok := dst.(io.Seeker); ok {
			if _, err := s.Seek(0, io.SeekStart); err != nil {
				return err
			}
		}
		if t, ok := dst.(interface{ Truncate(int64) error }); ok {
			if err := t.Truncate(0); err != nil {
				return err
			}
		}
		h := newHasher()
		n, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(body, limit+1))
		if err != nil {
			var pe *fs.PathError
			if errors.As(err, &pe) {
				// The local file could not be written: not Drive's doing.
				return &writeError{pe.Err}
			}
			return d.readError(ctx, err)
		}
		if n > limit {
			return errPDFTooLarge
		}
		got = h.digest()
		return nil
	})
	return got, err
}

// createTemp makes a new hidden temporary file in the folder, mode 0600.
func (f *folder) createTemp() (*os.File, string, error) {
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return nil, "", err
	}
	tmp := tempPrefix + hex.EncodeToString(rnd[:])
	file, err := f.root.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, "", err
	}
	// A umask can only narrow the mode; it is 0600 whatever the process
	// inherited.
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		f.root.Remove(tmp)
		return nil, "", err
	}
	return file, tmp, nil
}

// commit puts the temporary file tmp, written and closed, at name. The
// name must be a generated one. With replace empty, the name must still be
// free: the file is linked into place, which fails when something took the
// name while the PDF downloaded. With replace set, the file at name must
// still have that SHA-256, or be gone, so an edit made during the download
// is not overwritten. tmp is removed in every case.
func (f *folder) commit(tmp, name, replace string) error {
	defer f.root.Remove(tmp)
	if !f.gen.MatchString(name) || !tempName.MatchString(tmp) {
		return fmt.Errorf("refusing to write %q: it is not a PDF file name", name)
	}
	if replace != "" {
		got, err := f.measure(name)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// Gone in the meantime: the name is to be free, as below.
		case err != nil || got.SHA256 != replace:
			return errors.New("the file there was changed while the PDF downloaded, so it was left alone")
		default:
			return f.root.Rename(tmp, name)
		}
	}
	err := f.root.Link(tmp, name)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrExist):
		return errors.New("a file appeared at that name while the PDF downloaded, so it was left alone")
	}
	// A file system without hard links: the name is looked at once more and
	// the file renamed, which leaves a much shorter window.
	if f.present(name) {
		return errors.New("a file appeared at that name while the PDF downloaded, so it was left alone")
	}
	return f.root.Rename(tmp, name)
}

// rename moves the generated file from to the generated name to, which
// must be free.
func (f *folder) rename(from, to string) error {
	if !f.gen.MatchString(from) || !f.gen.MatchString(to) {
		return fmt.Errorf("refusing to rename %q to %q: not a PDF file name", from, to)
	}
	if f.present(to) {
		return fmt.Errorf("refusing to rename %q: %s is taken", from, to)
	}
	return f.root.Rename(from, to)
}

// measure reads a file of the folder and measures it, without following a
// link and without waiting on a file that is not a regular one. A file
// over MaxPDFBytes is an error: no PDF this source wrote is that large.
func (f *folder) measure(name string) (digest, error) {
	info, err := f.root.Lstat(name)
	if err != nil {
		return digest{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > pdfLimit {
		return digest{}, fmt.Errorf("%s is not a PDF file this tool wrote", name)
	}
	file, err := f.root.OpenFile(name, os.O_RDONLY|openFlags, 0)
	if err != nil {
		return digest{}, err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return digest{}, fmt.Errorf("%s is not a PDF file this tool wrote", name)
	}
	h := newHasher()
	n, err := io.Copy(h, io.LimitReader(file, pdfLimit+1))
	if err != nil {
		return digest{}, err
	}
	if n > pdfLimit {
		return digest{}, fmt.Errorf("%s is not a PDF file this tool wrote", name)
	}
	return h.digest(), nil
}
