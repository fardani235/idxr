package extract

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The external programs of the OCR fallback. Both come from common packages:
// pdftoppm from poppler, which also supplies pdftotext, and tesseract.
const (
	TesseractName = "tesseract"
	PdftoppmName  = "pdftoppm"
)

// Fixed bounds of the OCR fallback. They are constants, not settings.
const (
	// DefaultOCRTimeout bounds rendering and recognizing one page.
	DefaultOCRTimeout = 60 * time.Second
	// DefaultOCRMaxTSV bounds the TSV tesseract writes for one page.
	DefaultOCRMaxTSV = 4 << 20
	// DefaultOCRMaxText bounds the cleaned text of one page.
	DefaultOCRMaxText = 4 << 20
	// OCRFileTextMax bounds the page text one PDF holds: its text-layer
	// pages and every OCR page together.
	OCRFileTextMax = 64 << 20
	// OCRMemoryLimit is the address-space limit of each OCR process on Linux.
	OCRMemoryLimit = 2 << 30
	// OCRMinConfidence is the least mean word confidence, on tesseract's
	// scale of 0 to 100, of a page whose text is used.
	OCRMinConfidence = 60
	// OCRVersionTimeout bounds the one tesseract --version probe of a run.
	OCRVersionTimeout = 5 * time.Second
	// ocrVersionMaxOutput bounds what the version probe keeps.
	ocrVersionMaxOutput = 4 << 10
	// ocrWaitDelay is how long a pipeline waits for pipes a finished program
	// left open before it closes them.
	ocrWaitDelay = 2 * time.Second
)

// ocrParams are the fixed choices of the renderer and the recognizer. The
// command lines and the engine identity are both built from them, so the
// identity names exactly what produced a cached page.
type ocrParams struct {
	DPI    int
	Raster string
	Lang   string
	PSM    int
	Format string
}

// DefaultOCRLanguage is the tesseract language used when none is configured.
const DefaultOCRLanguage = "eng"

var defaultOCRParams = ocrParams{DPI: 300, Raster: "png", Lang: DefaultOCRLanguage, PSM: 6, Format: "tsv"}

// Bounds of an OCR language value: the tesseract names joined by "+".
const (
	// OCRLanguageMaxNames is the most names one value holds.
	OCRLanguageMaxNames = 8
	// OCRLanguageMaxName is the most bytes one name holds.
	OCRLanguageMaxName = 32
	// OCRLanguageMax is the most bytes the whole value holds.
	OCRLanguageMax = 64
)

// CheckOCRLanguage reports what is wrong with an OCR language value, or nil.
// A value is one to OCRLanguageMaxNames names joined by "+", at most
// OCRLanguageMax bytes; a name is 1 to OCRLanguageMaxName ASCII letters,
// digits, underscores, dashes, or slashes, starts with a letter or digit, and
// has no leading, trailing, or doubled slash, so "script/Latin" is a name.
//
// The value becomes one argument of tesseract and part of a file name
// tesseract opens under its data directory. The syntax therefore admits no
// dash at the start, which tesseract would read as an option, no dot, so no
// name can climb out of the data directory, and no leading slash, so no name
// is an absolute path. The error never holds the value.
func CheckOCRLanguage(v string) error {
	if v == "" {
		return errors.New("is empty")
	}
	if len(v) > OCRLanguageMax {
		return fmt.Errorf("is longer than %d bytes", OCRLanguageMax)
	}
	names := strings.Split(v, "+")
	if len(names) > OCRLanguageMaxNames {
		return fmt.Errorf("holds more than %d names", OCRLanguageMaxNames)
	}
	for _, name := range names {
		switch {
		case name == "":
			return errors.New("holds an empty name; names are joined by a single +")
		case len(name) > OCRLanguageMaxName:
			return fmt.Errorf("holds a name longer than %d bytes", OCRLanguageMaxName)
		}
		for i := 0; i < len(name); i++ {
			c := name[i]
			alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
			switch {
			case alnum:
			case i == 0:
				return errors.New("holds a name that does not start with a letter or a digit")
			case c == '/' && (i == len(name)-1 || name[i-1] == '/'):
				return errors.New("holds a name with a trailing or doubled slash")
			case c == '_' || c == '-' || c == '/':
			default:
				return errors.New("holds a character that is not an ASCII letter, a digit, _, -, /, or +")
			}
		}
	}
	return nil
}

func (p ocrParams) renderArgs(page int) []string {
	n := strconv.Itoa(page)
	// The single "-" is the PDF on standard input; with no output prefix the
	// one image goes to standard output. No file name is on the line.
	return []string{"-r", strconv.Itoa(p.DPI), "-f", n, "-l", n, "-" + p.Raster, "-singlefile", "-"}
}

func (p ocrParams) recognizeArgs() []string {
	return []string{"stdin", "stdout", "-l", p.Lang, "--psm", strconv.Itoa(p.PSM), p.Format}
}

// identity is the engine identity recorded with a cached page.
func (p ocrParams) identity(version string) string {
	if version == "" {
		version = "unknown"
	}
	return fmt.Sprintf("dpi=%d;raster=%s;tesseract=%s;lang=%s;psm=%d;fmt=%s", p.DPI, p.Raster, version, p.Lang, p.PSM, p.Format)
}

// The fixed environments of the two programs. tesseract needs the C locale,
// and one thread keeps one page from taking every core.
var (
	renderEnv    = []string{"LC_ALL=C"}
	recognizeEnv = []string{"LC_ALL=C", "OMP_THREAD_LIMIT=1"}
)

// OCRUnavailableError says OCR cannot run because a program is missing.
// Missing names the missing programs, tesseract first.
type OCRUnavailableError struct {
	Missing []string
}

func (e *OCRUnavailableError) Error() string {
	switch len(e.Missing) {
	case 0:
		return "OCR is unavailable"
	case 1:
		return e.Missing[0] + " is not installed"
	}
	return strings.Join(e.Missing, " and ") + " are not installed"
}

// OCRExtractor runs the OCR fallback: pdftoppm renders one page and
// tesseract recognizes it. The zero value looks both programs up on PATH.
type OCRExtractor struct {
	// Tesseract and Pdftoppm are the program paths. Empty means look the
	// program up with Find.
	Tesseract string
	Pdftoppm  string
	// Find resolves a program name; nil is exec.LookPath, which refuses a
	// match in the current directory, so a program in the indexed folder is
	// never run. A result that is not an absolute path counts as not found.
	Find func(name string) (string, error)
	// Language is the tesseract language: names joined by "+", as
	// CheckOCRLanguage accepts. Empty is DefaultOCRLanguage.
	Language string
	// Version reports the version of the tesseract at program; nil runs
	// TesseractVersion.
	Version func(ctx context.Context, program string) (string, error)
	// Timeout, MaxTSV, MaxText, and MemoryLimit replace the fixed bounds
	// for a test; zero is the default.
	Timeout     time.Duration
	MaxTSV      int64
	MaxText     int64
	MemoryLimit uint64
}

// NoOCR is an extractor that never finds the OCR programs. Tests use it so a
// machine that has tesseract installed behaves like one that does not.
func NoOCR() OCRExtractor {
	return OCRExtractor{Find: func(name string) (string, error) { return "", exec.ErrNotFound }}
}

// Prepare resolves both programs. It returns an *OCRUnavailableError naming
// what is missing, and refuses a language CheckOCRLanguage does not accept,
// so no other value is ever an argument of tesseract. It runs nothing; the
// version probe runs once, the first time the engine identity is asked for.
func (e OCRExtractor) Prepare() (*OCREngine, error) {
	params := defaultOCRParams
	if e.Language != "" {
		if err := CheckOCRLanguage(e.Language); err != nil {
			return nil, fmt.Errorf("the OCR language %w", err)
		}
		params.Lang = e.Language
	}
	find := e.Find
	if find == nil {
		find = exec.LookPath
	}
	resolve := func(set, name string) string {
		if set != "" {
			return set
		}
		p, err := find(name)
		if err != nil || !filepath.IsAbs(p) {
			return ""
		}
		return p
	}
	tess := resolve(e.Tesseract, TesseractName)
	ppm := resolve(e.Pdftoppm, PdftoppmName)
	var missing []string
	if tess == "" {
		missing = append(missing, TesseractName)
	}
	if ppm == "" {
		missing = append(missing, PdftoppmName)
	}
	if len(missing) > 0 {
		return nil, &OCRUnavailableError{Missing: missing}
	}
	g := &OCREngine{
		tesseract: tess, pdftoppm: ppm, params: params,
		version: e.Version, timeout: e.Timeout, maxTSV: e.MaxTSV, maxText: e.MaxText, memory: e.MemoryLimit,
	}
	if g.version == nil {
		g.version = TesseractVersion
	}
	if g.timeout <= 0 {
		g.timeout = DefaultOCRTimeout
	}
	if g.maxTSV <= 0 {
		g.maxTSV = DefaultOCRMaxTSV
	}
	if g.maxText <= 0 {
		g.maxText = DefaultOCRMaxText
	}
	if g.memory == 0 {
		g.memory = OCRMemoryLimit
	}
	return g, nil
}

// OCREngine is a prepared OCR fallback for one indexing run. It is safe for
// concurrent use.
type OCREngine struct {
	tesseract, pdftoppm string
	params              ocrParams
	version             func(ctx context.Context, program string) (string, error)
	timeout             time.Duration
	maxTSV, maxText     int64
	memory              uint64

	once     sync.Once
	identity string
}

// Language is the tesseract language the engine recognizes with.
func (g *OCREngine) Language() string { return g.params.Lang }

// MaxText is the most cleaned text one page can yield.
func (g *OCREngine) MaxText() int64 { return g.maxText }

// Identity is the engine identity recorded with a cached page: the renderer
// resolution and format, the tesseract version or "unknown", the language,
// the page segmentation mode, and the output format. The version is probed
// once; a failed probe is not an error.
func (g *OCREngine) Identity() string {
	g.once.Do(func() {
		// The probe has its own deadline and is not cut short by the run: an
		// interrupted run must not leave a wrong identity behind.
		ctx, cancel := context.WithTimeout(context.Background(), OCRVersionTimeout)
		defer cancel()
		v, err := g.version(ctx, g.tesseract)
		if err != nil || !validVersion(v) {
			v = ""
		}
		g.identity = g.params.identity(v)
	})
	return g.identity
}

// OCRPage is one recognized page: its cleaned text and its confidence, the
// mean confidence of its recognized words. A page without words has empty
// text and confidence 0.
type OCRPage struct {
	Text       string
	Confidence float64
}

// tesseractVersionLine is what tesseract --version prints first. The version
// is held to the characters a version has, so nothing else from the output is
// ever kept.
var tesseractVersionLine = regexp.MustCompile(`(?m)^tesseract v?([0-9][0-9A-Za-z.+~-]{0,31})\r?$`)

var versionChars = regexp.MustCompile(`^[0-9][0-9A-Za-z.+~-]{0,31}$`)

func validVersion(v string) bool { return versionChars.MatchString(v) }

// ParseTesseractVersion finds the version in the output of tesseract
// --version, or returns "".
func ParseTesseractVersion(output string) string {
	if m := tesseractVersionLine.FindStringSubmatch(output); m != nil {
		return m[1]
	}
	return ""
}

// TesseractVersion runs program --version with a fixed environment, a bounded
// output, and the version timeout, and returns the version it reports, or ""
// when it reports none. No file is named and no shell is involved.
func TesseractVersion(ctx context.Context, program string) (string, error) {
	return probeVersion(ctx, program, []string{"--version"}, ParseTesseractVersion)
}

// pdftoppmVersionLine is what pdftoppm -v prints.
var pdftoppmVersionLine = regexp.MustCompile(`(?m)^pdftoppm version ([0-9][0-9A-Za-z.+~-]{0,31})\r?$`)

// ParsePdftoppmVersion finds the version in the output of pdftoppm -v, or
// returns "".
func ParsePdftoppmVersion(output string) string {
	if m := pdftoppmVersionLine.FindStringSubmatch(output); m != nil {
		return m[1]
	}
	return ""
}

// PdftoppmVersion runs program -v like TesseractVersion.
func PdftoppmVersion(ctx context.Context, program string) (string, error) {
	return probeVersion(ctx, program, []string{"-v"}, ParsePdftoppmVersion)
}

func probeVersion(ctx context.Context, program string, args []string, parse func(string) string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, OCRVersionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Env = []string{"LC_ALL=C"}
	var out limitedBuffer
	out.max = ocrVersionMaxOutput
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.WaitDelay = time.Second
	ownGroup(cmd)
	err := cmd.Run()
	// A version that was printed counts, also when the program then failed.
	if v := parse(out.String()); v != "" {
		return v, nil
	}
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", errors.New("it did not answer in time")
		}
		return "", ctx.Err()
	}
	if _, exit := errors.AsType[*exec.ExitError](err); err != nil && !exit {
		return "", errors.New("it could not be run")
	}
	return "", nil
}

// pipeline is the two processes of one page and the right to signal them.
// Their group is signalled only while its leader is unreaped, so the group id
// cannot have been given to another process.
type pipeline struct {
	mu     sync.Mutex
	reaped bool
	pgid   int
	procs  []*os.Process
}

func (p *pipeline) kill() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.reaped {
		killGroup(p.pgid, p.procs)
	}
}

// Page renders page (numbered from 1) of the PDF data and recognizes it.
//
// The PDF goes to pdftoppm on standard input and the image goes straight to
// tesseract through a pipe; the TSV comes back on tesseract's standard
// output. Arguments are fixed, no shell is involved, no file is named, and no
// temporary file is written. The page number is the only value that changes.
//
// Both programs share a process group on Unix, which is killed on timeout,
// output overflow, cancellation, and after the run, so neither, nor any child
// either starts, outlives the call. On Linux both get the address-space limit
// before the PDF is written to the renderer.
//
// A cancelled ctx returns its error. Any other failure is an error naming the
// program, with at most the first line of its error output; recognized text
// is never put in an error.
func (g *OCREngine) Page(ctx context.Context, data []byte, page int) (OCRPage, error) {
	if page < 1 {
		return OCRPage{}, fmt.Errorf("invalid page number %d", page)
	}
	if err := ctx.Err(); err != nil {
		return OCRPage{}, err
	}
	tctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()

	// Three pipes: the PDF into the renderer, the image from the renderer to
	// the recognizer, and the TSV out of the recognizer. The parent's copies
	// of the children's ends are closed once both have started, so a program
	// that exits closes its pipes for the other.
	var files []*os.File
	closeAll := func() {
		for _, f := range files {
			f.Close()
		}
		files = nil
	}
	defer closeAll()
	pipe := func() (*os.File, *os.File, error) {
		r, w, err := os.Pipe()
		if err == nil {
			files = append(files, r, w)
		}
		return r, w, err
	}
	inR, inW, err := pipe()
	if err != nil {
		return OCRPage{}, fmt.Errorf("OCR could not start: %w", err)
	}
	imgR, imgW, err := pipe()
	if err != nil {
		return OCRPage{}, fmt.Errorf("OCR could not start: %w", err)
	}
	tsvR, tsvW, err := pipe()
	if err != nil {
		return OCRPage{}, fmt.Errorf("OCR could not start: %w", err)
	}

	render := exec.Command(g.pdftoppm, g.params.renderArgs(page)...)
	render.Env = renderEnv
	render.Stdin, render.Stdout = inR, imgW
	var renderErr limitedBuffer
	renderErr.max = 4 << 10
	render.Stderr = &renderErr
	render.WaitDelay = ocrWaitDelay
	inGroup(render, 0)
	if err := render.Start(); err != nil {
		return OCRPage{}, startError(PdftoppmName, err)
	}
	p := &pipeline{pgid: render.Process.Pid, procs: []*os.Process{render.Process}}

	recognize := exec.Command(g.tesseract, g.params.recognizeArgs()...)
	recognize.Env = recognizeEnv
	recognize.Stdin, recognize.Stdout = imgR, tsvW
	var recognizeErr limitedBuffer
	recognizeErr.max = 4 << 10
	recognize.Stderr = &recognizeErr
	recognize.WaitDelay = ocrWaitDelay
	inGroup(recognize, p.pgid)
	if err := recognize.Start(); err != nil {
		p.kill()
		closeAll()
		p.mu.Lock()
		p.reaped = true
		p.mu.Unlock()
		_ = render.Wait()
		return OCRPage{}, startError(TesseractName, err)
	}
	p.procs = append(p.procs, recognize.Process)
	// Before any input exists for either program to grow on.
	limitMemory(render.Process.Pid, g.memory)
	limitMemory(recognize.Process.Pid, g.memory)

	// Keep only the parent's ends: the PDF writer and the TSV reader.
	inR.Close()
	imgR.Close()
	imgW.Close()
	tsvW.Close()
	files = []*os.File{inW, tsvR}

	stop := make(chan struct{})
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		select {
		case <-tctx.Done():
			p.kill()
			// Safe after a wait, unlike a signal to the group: they stop a
			// program that is still running once the group may no longer be
			// signalled.
			_ = render.Process.Kill()
			_ = recognize.Process.Kill()
		case <-stop:
		}
	}()
	written := make(chan struct{})
	go func() {
		defer close(written)
		// The bytes are held until the renderer has them all, or has gone.
		_, _ = inW.Write(data)
		inW.Close()
	}()

	out, readErr := io.ReadAll(io.LimitReader(tsvR, g.maxTSV+1))
	tooLarge := int64(len(out)) > g.maxTSV
	if tooLarge {
		p.kill()
	}
	tsvR.Close()
	recognizeWait := recognize.Wait()
	// The renderer leads the group. Wait for it to end without reaping it, so
	// the group can still be signalled safely; the watcher kills it when the
	// timeout or the run ends first. Whatever either program started and left
	// behind then goes too.
	if awaitExit(render.Process.Pid) || tooLarge || tctx.Err() != nil {
		p.kill()
	}
	p.mu.Lock()
	p.reaped = true
	p.mu.Unlock()
	renderWait := render.Wait()
	close(stop)
	<-watched
	// A renderer that never read its input has gone; unblock the writer.
	inW.Close()
	<-written
	files = nil

	// A language tesseract could not load is a failure whatever its exit
	// status: with one of several languages missing it recognizes with the
	// rest and exits 0, and the page would be kept as recognized with them
	// all.
	unloaded := unloadedLanguage(recognizeErr.String())
	switch {
	case ctx.Err() != nil:
		return OCRPage{}, ctx.Err()
	case !tooLarge && renderWait == nil && recognizeWait == nil && readErr == nil && unloaded == nil:
		return parseTSV(out, g.maxText)
	case tctx.Err() != nil:
		return OCRPage{}, fmt.Errorf("%s and %s did not finish within %s", PdftoppmName, TesseractName, g.timeout)
	case tooLarge:
		return OCRPage{}, fmt.Errorf("%s produced more than %s of output", TesseractName, mib(g.maxTSV))
	case unloaded != nil && (renderWait == nil || brokenPipe(renderWait)):
		// Also when the renderer was ended by the pipe the recognizer left
		// behind: without the data of any of its languages tesseract fails
		// before it reads the image, and it is the one to name.
		return OCRPage{}, unloaded
	case renderWait != nil && !(recognizeWait != nil && brokenPipe(renderWait)):
		return OCRPage{}, programError(PdftoppmName, renderErr.String(), renderWait)
	case recognizeWait != nil:
		// Also when the renderer was ended by the pipe the recognizer left
		// behind: a recognizer that fails before it reads the image is the
		// one to name.
		return OCRPage{}, programError(TesseractName, recognizeErr.String(), recognizeWait)
	}
	return OCRPage{}, fmt.Errorf("%s output could not be read", TesseractName)
}

// unloadedPrefix starts the line tesseract writes to its error output for
// each language whose data it could not load, followed by the language in
// single quotes.
const unloadedPrefix = "Failed loading language"

// unloadedLanguage is the failure of a page whose recognizer said it could
// not load a language, or nil when it said no such thing. The language is
// named when it is one the syntax of a language accepts, which is all the
// engine ever asks for; nothing else from the error output is kept.
func unloadedLanguage(stderr string) error {
	for line := range strings.SplitSeq(stderr, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), unloadedPrefix)
		if !ok {
			continue
		}
		name := strings.Trim(strings.TrimSpace(rest), "'")
		if name == "" || strings.Contains(name, "+") || CheckOCRLanguage(name) != nil {
			return fmt.Errorf("%s failed: the data of a language is not installed", TesseractName)
		}
		return fmt.Errorf("%s failed: the data of the language %s is not installed", TesseractName, name)
	}
	return nil
}

func startError(program string, err error) error {
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return &OCRUnavailableError{Missing: []string{program}}
	}
	return fmt.Errorf("%s could not start", program)
}

// programError names a program that failed, with the first line of what it
// wrote to its error output, or its exit status.
func programError(program, stderr string, err error) error {
	msg := firstLine(stderr)
	if msg == "" {
		var exit *exec.ExitError
		switch {
		case errors.As(err, &exit):
			msg = exit.ProcessState.String()
		case errors.Is(err, exec.ErrWaitDelay):
			msg = "it left its output open after it exited"
		default:
			msg = "it did not finish"
		}
	}
	return fmt.Errorf("%s failed: %s", program, msg)
}

func mib(n int64) string {
	if n >= 1<<20 && n%(1<<20) == 0 {
		return fmt.Sprintf("%d MiB", n>>20)
	}
	return fmt.Sprintf("%d bytes", n)
}

// tsvHeader is the first line of tesseract's TSV output.
const tsvHeader = "level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext"

// errBadTSV is a TSV stream that cannot be read: no header, or a row that is
// not a TSV row of tesseract.
var errBadTSV = errors.New(TesseractName + " produced output that is not its TSV")

// parseTSV reads the recognized page from tesseract's TSV output. Words are
// joined by spaces within a line, and lines are separated by line breaks in
// their output order. The confidence is the mean confidence of the words with
// text; layout rows, whose confidence is negative, are ignored. A header with
// no word rows is an empty page with confidence 0, while missing or
// headerless output is an error.
func parseTSV(out []byte, maxText int64) (OCRPage, error) {
	rest := out
	next := func() ([]byte, bool) {
		if len(rest) == 0 {
			return nil, false
		}
		line := rest
		if i := bytes.IndexByte(rest, '\n'); i >= 0 {
			line, rest = rest[:i], rest[i+1:]
		} else {
			rest = nil
		}
		return bytes.TrimSuffix(line, []byte("\r")), true
	}
	header, ok := next()
	if !ok || string(header) != tsvHeader {
		return OCRPage{}, errBadTSV
	}
	var (
		text    []byte
		lineKey string
		words   int
		sum     float64
	)
	for {
		line, ok := next()
		if !ok {
			break
		}
		if len(line) == 0 {
			continue
		}
		f := bytes.Split(line, []byte("\t"))
		if len(f) != 12 {
			return OCRPage{}, errBadTSV
		}
		for _, n := range f[:10] {
			if _, err := strconv.Atoi(string(n)); err != nil {
				return OCRPage{}, errBadTSV
			}
		}
		conf, err := strconv.ParseFloat(string(f[10]), 64)
		if err != nil || math.IsNaN(conf) || conf > 100 {
			return OCRPage{}, errBadTSV
		}
		word := bytes.TrimSpace(f[11])
		if string(f[0]) != "5" || conf < 0 || len(word) == 0 {
			continue
		}
		key := string(bytes.Join(f[1:5], []byte("\t")))
		switch {
		case words == 0:
		case key != lineKey:
			text = append(text, '\n')
		default:
			text = append(text, ' ')
		}
		lineKey = key
		text = append(text, word...)
		words++
		sum += conf
	}
	if words == 0 {
		return OCRPage{}, nil
	}
	clean, ok := cleanText(text, maxText)
	if !ok {
		return OCRPage{}, fmt.Errorf("%s produced more than %s of text", TesseractName, mib(maxText))
	}
	return OCRPage{Text: clean, Confidence: sum / float64(words)}, nil
}

// Confident reports whether the page's confidence reaches OCRMinConfidence.
// A page is used only when it is confident and holds enough text.
func (p OCRPage) Confident() bool { return p.Confidence >= OCRMinConfidence }

// ConfidenceText is the confidence as a reason names it: the whole number
// below it, so a page refused at 59.9 is not said to have 60.
func (p OCRPage) ConfidenceText() string {
	return strconv.Itoa(int(math.Floor(max(p.Confidence, 0))))
}

// FindTesseract resolves tesseract on PATH like FindPdftotext: a program in
// the current directory is never found.
func FindTesseract() (string, error) { return findOCRProgram(TesseractName) }

// FindPdftoppm resolves pdftoppm on PATH like FindPdftotext.
func FindPdftoppm() (string, error) { return findOCRProgram(PdftoppmName) }

func findOCRProgram(name string) (string, error) {
	p, err := exec.LookPath(name)
	if err != nil || !filepath.IsAbs(p) {
		return "", &OCRUnavailableError{Missing: []string{name}}
	}
	return p, nil
}
