package extract

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ocr-language, task 2.1: the syntax of an OCR language value.
func TestCheckOCRLanguage(t *testing.T) {
	name32 := strings.Repeat("a", 32)
	for _, v := range []string{
		"eng", "ind", "ind+eng", "script/Latin", "script/Latin+eng", "chi_sim", "chi_sim_vert", "a", "7seg",
		"best/eng", "a/b/c", "x-y", name32,
		"a+b+c+d+e+f+g+h",
		name32 + "+" + strings.Repeat("b", 31), // 64 bytes
	} {
		if err := CheckOCRLanguage(v); err != nil {
			t.Errorf("CheckOCRLanguage(%q) = %v, want nil", v, err)
		}
	}
	for _, v := range []string{
		"",
		"+", "eng+", "+eng", "eng++ind",
		"/eng", "eng/", "script//Latin", "eng+/ind", "eng+ind/",
		"-eng", "_eng", "eng+-l", "--psm", "-",
		"eng ind", " eng", "eng ", "eng\n", "eng\tind", "eng\x00", "eng\x1b[31m", "eng\x7f",
		"eng.traineddata", "../eng", "script/../eng", "..", ".",
		"eng,ind", "eng;ind", "eng=ind", "eng\\ind", "eng:ind", "eng*", "eng$HOME", "eng`id`", "eng'", `eng"`,
		"éng", "eng ", "ｅｎｇ",
		name32 + "a",
		"a+b+c+d+e+f+g+h+i",
		name32 + "+" + name32, // 65 bytes
		strings.Repeat("a", 1<<16),
	} {
		err := CheckOCRLanguage(v)
		if err == nil {
			t.Errorf("CheckOCRLanguage(%q) = nil, want an error", v)
			continue
		}
		// The message describes the fault and never holds the value.
		if msg := err.Error(); len(msg) > 120 || strings.ContainsAny(msg, "\n\r\x00\x1b") || (len(v) > 3 && strings.Contains(msg, v)) {
			t.Errorf("CheckOCRLanguage(%q) message %q", v, msg)
		}
	}
}

func FuzzCheckOCRLanguage(f *testing.F) {
	for _, s := range []string{"eng", "ind+eng", "script/Latin+eng", "-l", "../x", "a//b", "eng+", strings.Repeat("a", 70)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, v string) {
		if CheckOCRLanguage(v) != nil {
			return
		}
		// Whatever is accepted is safe as an argument and as a name under
		// the data directory, and cannot break the engine identity apart.
		if v == "" || len(v) > OCRLanguageMax || v[0] == '-' || v[0] == '/' || strings.Contains(v, "..") ||
			strings.ContainsAny(v, ". ;=\\\x00\n\r\t") || strings.Contains(v, "//") {
			t.Fatalf("accepted %q", v)
		}
		for _, name := range strings.Split(v, "+") {
			if name == "" || name[0] == '-' || name[0] == '/' || name[len(name)-1] == '/' {
				t.Fatalf("accepted %q", v)
			}
		}
		for i := 0; i < len(v); i++ {
			if v[i] <= ' ' || v[i] >= 0x7f {
				t.Fatalf("accepted %q", v)
			}
		}
	})
}

// recognizerArgs runs one page through a fake recognizer that logs its
// arguments, and returns them one per line.
func recognizerArgs(t *testing.T, language string) (string, *OCREngine) {
	t.Helper()
	logs := t.TempDir()
	e, _ := fakeOCR(t, pageRender,
		`printf '%s\n' "$@" > `+logs+`/ocr.args; echo "$#" > `+logs+`/ocr.count; cat > /dev/null; printf '%s' '`+tsv("1 90 hello")+`'`)
	e.Language = language
	g := prepare(t, e)
	if _, err := g.Page(context.Background(), []byte("pdf"), 1); err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(filepath.Join(logs, "ocr.args"))
	if err != nil {
		t.Fatal(err)
	}
	count, _ := os.ReadFile(filepath.Join(logs, "ocr.count"))
	if strings.TrimSpace(string(count)) != "7" {
		t.Fatalf("the recognizer got %s arguments, want 7: %q", strings.TrimSpace(string(count)), args)
	}
	return string(args), g
}

// ocr-language, task 2.1: the language is the single -l argument, the other
// arguments stay fixed, and the identity carries the language.
func TestOCRLanguageArgumentAndIdentity(t *testing.T) {
	if DefaultOCRLanguage != "eng" {
		t.Fatalf("DefaultOCRLanguage = %q", DefaultOCRLanguage)
	}
	seen := map[string]bool{}
	for _, c := range []struct{ set, want string }{
		{"", "eng"},
		{"eng", "eng"},
		{"ind+eng", "ind+eng"},
		{"script/Latin+eng", "script/Latin+eng"},
	} {
		args, g := recognizerArgs(t, c.set)
		if want := "stdin\nstdout\n-l\n" + c.want + "\n--psm\n6\ntsv\n"; args != want {
			t.Fatalf("language %q: recognizer arguments %q, want %q", c.set, args, want)
		}
		if g.Language() != c.want {
			t.Fatalf("language %q: engine language %q", c.set, g.Language())
		}
		id := g.Identity()
		if want := "dpi=300;raster=png;tesseract=5.3.0;lang=" + c.want + ";psm=6;fmt=tsv"; id != want {
			t.Fatalf("language %q: identity %q, want %q", c.set, id, want)
		}
		if c.set != "" && c.set != "eng" && seen[id] {
			t.Fatalf("identity %q did not change with the language", id)
		}
		seen[id] = true
	}
	// The default is not changed by a prepared engine of another language.
	if defaultOCRParams.Lang != "eng" {
		t.Fatalf("the default language became %q", defaultOCRParams.Lang)
	}
	// The bounds are the fixed ones whatever the language.
	e, _ := fakeOCR(t, pageRender, `cat > /dev/null`)
	e.Language = "ind+eng"
	g := prepare(t, e)
	if g.timeout != DefaultOCRTimeout || g.maxTSV != DefaultOCRMaxTSV || g.maxText != DefaultOCRMaxText || g.memory != OCRMemoryLimit {
		t.Fatalf("bounds changed with the language: %+v", g)
	}
}

// ocr-language, task 2.1: a language the syntax refuses never reaches the
// command line: no engine is prepared, and the error does not hold the value.
func TestOCRLanguageInvalidIsNotRun(t *testing.T) {
	logs := t.TempDir()
	for _, bad := range []string{"-l", "--tessdata-dir", "../../etc/passwd", "/etc/passwd", "eng ind", "eng\n--psm", "eng+", strings.Repeat("x", 4096)} {
		e, _ := fakeOCR(t, `touch `+logs+`/ran; cat > /dev/null`, `touch `+logs+`/ran; cat > /dev/null`)
		e.Language = bad
		g, err := e.Prepare()
		if err == nil || g != nil {
			t.Fatalf("language %q was prepared", bad)
		}
		if msg := err.Error(); !strings.HasPrefix(msg, "the OCR language ") || len(msg) > 160 || strings.ContainsAny(msg, "\n\x00") ||
			(len(bad) > 3 && strings.Contains(msg, bad)) {
			t.Fatalf("language %q: error %q", bad, msg)
		}
	}
	if _, err := os.Stat(filepath.Join(logs, "ran")); err == nil {
		t.Fatal("a program was run for an invalid language")
	}
}

// ocr-language, task 2.1: tesseract failing for missing language data is a
// page failure like any other: the program is named, with the language whose
// data is missing, and no recognized text is quoted.
func TestOCRMissingLanguagePack(t *testing.T) {
	const secret = "SECRET-RECOGNIZED-WORDS"
	// What tesseract 5 writes when the data of its only language is missing.
	e, _ := fakeOCR(t, pageRender, `cat > /dev/null; printf '%s' '`+tsv("1 90 "+secret)+`'
printf "Error opening data file /usr/share/tesseract-ocr/5/tessdata/%s.traineddata\nPlease make sure the TESSDATA_PREFIX environment variable is set\nFailed loading language '%s'\nTesseract couldn't load any languages!\n" "$4" "$4" >&2; exit 1`)
	e.Language = "ind"
	page, err := prepare(t, e).Page(context.Background(), []byte("pdf"), 3)
	if err == nil {
		t.Fatalf("a missing language pack recognized %+v", page)
	}
	if page.Text != "" {
		t.Fatalf("a failed page holds text %q", page.Text)
	}
	msg := err.Error()
	if msg != "tesseract failed: the data of the language ind is not installed" {
		t.Fatalf("error %q", msg)
	}
	if strings.Contains(msg, secret) || strings.Contains(msg, "\n") {
		t.Fatalf("error %q quotes text or is not one line", msg)
	}

	// One of several languages is missing: tesseract recognizes with the
	// rest and exits 0. The page is a failure all the same, so it is not
	// kept as recognized with every language, and is tried again later.
	e, _ = fakeOCR(t, pageRender, `cat > /dev/null; printf '%s' '`+tsv("1 90 "+secret)+`'
printf "Error opening data file /usr/share/tesseract-ocr/5/tessdata/ind.traineddata\nPlease make sure the TESSDATA_PREFIX environment variable is set\nFailed loading language 'ind'\n" >&2`)
	e.Language = "ind+eng"
	page, err = prepare(t, e).Page(context.Background(), []byte("pdf"), 1)
	if err == nil || page.Text != "" {
		t.Fatalf("a page recognized without one of its languages was used: %+v", page)
	}
	if err.Error() != "tesseract failed: the data of the language ind is not installed" || strings.Contains(err.Error(), secret) {
		t.Fatalf("error %q", err)
	}
	// A slash-named pack is named too.
	e, _ = fakeOCR(t, pageRender, `cat > /dev/null; printf "Failed loading language 'script/Latin'\n" >&2; exit 1`)
	e.Language = "script/Latin"
	if _, err = prepare(t, e).Page(context.Background(), []byte("pdf"), 1); err == nil ||
		err.Error() != "tesseract failed: the data of the language script/Latin is not installed" {
		t.Fatalf("error %v", err)
	}
	// Other error output of a page that was recognized is not a failure.
	e, _ = fakeOCR(t, pageRender, `cat > /dev/null; printf '%s' '`+tsv("1 90 fine")+`'; echo 'Estimating resolution as 300' >&2`)
	if page, err = prepare(t, e).Page(context.Background(), []byte("pdf"), 1); err != nil || page.Text != "fine" {
		t.Fatalf("%+v %v", page, err)
	}
}

// ocr-language, task 2.1: what is named from tesseract's error output is a
// language of the accepted syntax or nothing; the output itself is not kept.
func TestUnloadedLanguage(t *testing.T) {
	for stderr, want := range map[string]string{
		"":                                                              "",
		"Estimating resolution as 300\n":                                "",
		"Error opening data file x\n":                                   "",
		"Failed loading language 'ind'\n":                               "tesseract failed: the data of the language ind is not installed",
		"a\r\nFailed loading language 'ind'\r\n":                        "tesseract failed: the data of the language ind is not installed",
		"Failed loading language 'chi_sim'":                             "tesseract failed: the data of the language chi_sim is not installed",
		"Failed loading language\n":                                     "tesseract failed: the data of a language is not installed",
		"Failed loading language ''\n":                                  "tesseract failed: the data of a language is not installed",
		"Failed loading language '\x1b[2J'\n":                           "tesseract failed: the data of a language is not installed",
		"Failed loading language '../../etc/passwd'\n":                  "tesseract failed: the data of a language is not installed",
		"Failed loading language 'a+b'\n":                               "tesseract failed: the data of a language is not installed",
		"Failed loading language '" + strings.Repeat("x", 3000) + "'\n": "tesseract failed: the data of a language is not installed",
	} {
		err := unloadedLanguage(stderr)
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("unloadedLanguage(%q) = %q, want %q", stderr, got, want)
		}
	}
}
