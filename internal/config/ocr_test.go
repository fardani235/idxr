package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// ocrFile writes a version 2 configuration file whose ocr member is section,
// or that has none when section is empty, and returns its path.
func ocrFile(t *testing.T, section string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "idxr", "config.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	member := ""
	if section != "" {
		member = `, "ocr": ` + section
	}
	if err := os.WriteFile(path, []byte(`{"version": 2`+member+`}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// ocrMember is the ocr member of the file at path, and whether it has one.
func ocrMember(t *testing.T, path string) (any, bool) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	v, ok := doc["ocr"]
	return v, ok
}

// ocr-language 1.1: an absent, null, or empty section, and an empty value,
// are the default, and none of them is filled in.
func TestOCRLanguageDefaults(t *testing.T) {
	for name, c := range map[string]struct {
		section string
		present bool
	}{
		"absent":        {"", false},
		"null section":  {"null", false},
		"empty section": {"{}", true},
		"empty value":   {`{"language": ""}`, true},
		"unknown key":   {`{"future": 1}`, true},
	} {
		cfg, _, err := Load(ocrFile(t, c.section))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if cfg.OCRLanguage() != "eng" {
			t.Errorf("%s: effective language %q", name, cfg.OCRLanguage())
		}
		if (cfg.OCR != nil) != c.present {
			t.Errorf("%s: section %+v, want present %t", name, cfg.OCR, c.present)
		}
		if cfg.OCR != nil && cfg.OCR.Language != "" {
			t.Errorf("%s: the default was written into the section: %+v", name, cfg.OCR)
		}
	}
	if d := Default(); d.OCR != nil || d.OCRLanguage() != "eng" {
		t.Fatalf("default %+v %q", d.OCR, d.OCRLanguage())
	}
	if c := (Config{OCR: &OCR{}}); c.OCRLanguage() != "eng" {
		t.Fatalf("empty in memory: %q", c.OCRLanguage())
	}
	if v := CurrentVersion; v != 2 {
		t.Fatalf("the version moved to %d; a new key with a default does not move it", v)
	}
}

// ocr-language 1.1: valid values are kept as written.
func TestOCRLanguageValid(t *testing.T) {
	for _, v := range []string{"eng", "ind", "ind+eng", "script/Latin", "script/Latin+eng", "chi_sim+chi_tra_vert",
		"a+b+c+d+e+f+g+h", strings.Repeat("a", 32) + "+" + strings.Repeat("b", 31)} {
		cfg, _, err := Load(ocrFile(t, `{"language": "`+v+`"}`))
		if err != nil || cfg.OCR == nil || cfg.OCR.Language != v || cfg.OCRLanguage() != v {
			t.Errorf("%s: %+v %v", v, cfg.OCR, err)
		}
	}
	// The key is found whatever its letter case, and the exact one wins.
	for section, want := range map[string]string{
		`{"Language": "ind"}`:                                       "ind",
		`{"LANGUAGE": "deu", "language": "ind"}`:                    "ind",
		`{"LANGUAGE": "deu", "Language": "fra"}`:                    "deu",
		`{"language": "ind", "LANGUAGE": "deu", "lAnGuAgE": "fra"}`: "ind",
	} {
		for range 8 { // a map is walked in no order; the answer is the same
			cfg, _, err := Load(ocrFile(t, section))
			if err != nil || cfg.OCRLanguage() != want {
				t.Fatalf("%s: %q %v, want %q", section, cfg.OCRLanguage(), err, want)
			}
		}
	}
}

// ocr-language 1.1: a wrong shape is refused naming ocr.language, without a
// Go type name.
func TestOCRLanguageShapes(t *testing.T) {
	for name, section := range map[string]string{
		"a string section": `"ind"`,
		"a list section":   `["ind"]`,
		"a number section": `7`,
		"a true section":   `true`,
		"a null language":  `{"language": null}`,
		"a number":         `{"language": 7}`,
		"a list":           `{"language": ["ind", "eng"]}`,
		"an object":        `{"language": {"name": "ind"}}`,
		"a boolean":        `{"language": false}`,
		"a cased null":     `{"Language": null}`,
	} {
		_, _, err := Load(ocrFile(t, section))
		if err == nil {
			t.Errorf("%s was accepted", name)
			continue
		}
		if msg := err.Error(); !strings.Contains(msg, "ocr.language") || strings.Contains(msg, "config.OCR") ||
			strings.Contains(msg, "Go ") || strings.Contains(msg, "unmarshal") {
			t.Errorf("%s: %q", name, msg)
		}
	}
}

// ocr-language 1.1: an invalid value is refused naming ocr.language, on one
// line, bounded, and without a raw control character.
func TestOCRLanguageRefusals(t *testing.T) {
	long := strings.Repeat("x", 5000)
	for name, v := range map[string]string{
		"an empty part":       "eng+",
		"a leading plus":      "+eng",
		"a doubled plus":      "eng++ind",
		"a leading slash":     "/eng",
		"a trailing slash":    "script/",
		"a doubled slash":     "script//Latin",
		"an empty segment":    "eng+script//Latin",
		"a leading dash":      "-eng",
		"an option":           "--tessdata-dir",
		"a leading underline": "_eng",
		"a space":             "ind eng",
		"padding":             " eng",
		"a tab":               "ind\teng",
		"a line break":        "ind\neng",
		"an escape":           "eng\x1b[2J",
		"a NUL":               "eng\x00",
		"a dot":               "eng.traineddata",
		"a parent folder":     "../eng",
		"a comma":             "ind,eng",
		"a semicolon":         "eng;psm=0",
		"not ASCII":           "éng",
		"a long name":         strings.Repeat("a", 33),
		"nine names":          "a+b+c+d+e+f+g+h+i",
		"over the total":      strings.Repeat("a", 32) + "+" + strings.Repeat("b", 32),
		"enormous":            long,
		"enormous controls":   strings.Repeat("\x1b[31m\n", 2000),
	} {
		c := Default()
		c.OCR = &OCR{Language: v}
		err := c.Normalize()
		if err == nil {
			t.Errorf("%s (%q) was accepted", name, v)
			continue
		}
		msg := err.Error()
		if !strings.HasPrefix(msg, "ocr.language ") {
			t.Errorf("%s: %q does not start with the setting", name, msg)
		}
		if len(msg) > 400 || strings.ContainsAny(msg, "\n\r\t\x00\x1b") {
			t.Errorf("%s: the message is not one bounded line: %q", name, msg)
		}
		if len(v) > 100 && strings.Contains(msg, v) {
			t.Errorf("%s: the message holds the whole value", name)
		}
		// The same value in a file is refused the same way.
		quoted, _ := json.Marshal(v)
		if _, _, err := Load(ocrFile(t, `{"language": `+string(quoted)+`}`)); err == nil || !strings.Contains(err.Error(), "ocr.language") ||
			strings.ContainsAny(err.Error(), "\n\x1b\x00") {
			t.Errorf("%s in a file: %v", name, err)
		}
		// And is never saved.
		p := filepath.Join(t.TempDir(), "config.json")
		if err := Save(p, c); err == nil {
			t.Errorf("%s was saved", name)
		} else if _, serr := os.Stat(p); serr == nil {
			t.Errorf("%s: a file was written", name)
		}
	}
}

// ocr-language 1.1: a save keeps the section out of a file that has none,
// keeps it with the keys this build does not know, and removes it when the
// section is cleared.
func TestOCRLanguageSave(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	cfg := Default()
	if err := Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	if _, ok := ocrMember(t, p); ok {
		t.Fatal("an absent section was written")
	}

	os.WriteFile(p, []byte(`{"version": 2, "ocr": {"language": "ind+eng", "future": 1}, "tui": {"motion": "off"}}`), 0o600)
	cfg, _, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Chat.ContextTokens = 4096 // something else changes and is saved
	if err := Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"language": "ind+eng", "future": float64(1)}
	if got, _ := ocrMember(t, p); !reflect.DeepEqual(got, want) {
		t.Fatalf("the section was not kept: %v", got)
	}

	// Another language replaces the value and keeps the unknown key.
	cfg.OCR = &OCR{Language: "script/Latin"}
	if err := Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	want["language"] = "script/Latin"
	if got, _ := ocrMember(t, p); !reflect.DeepEqual(got, want) {
		t.Fatalf("after a change: %v", got)
	}

	// An empty value saved over a set one resets it.
	cfg.OCR = &OCR{}
	if err := Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	if again, _, err := Load(p); err != nil || again.OCR == nil || again.OCRLanguage() != "eng" {
		t.Fatalf("%+v %v", again.OCR, err)
	}

	// The section was cleared: the file loses it, unknown key and all, and a
	// second clear changes nothing. The other sections are untouched.
	for range 2 {
		cfg.OCR = nil
		if err := Save(p, cfg); err != nil {
			t.Fatal(err)
		}
		if got, ok := ocrMember(t, p); ok {
			t.Fatalf("the cleared section is still there: %v", got)
		}
		again, _, err := Load(p)
		if err != nil || again.OCR != nil || again.OCRLanguage() != "eng" || again.Motion() != MotionOff {
			t.Fatalf("%+v %v", again, err)
		}
		cfg = again
	}

	// A section under another letter case is cleared too.
	os.WriteFile(p, []byte(`{"version": 2, "OCR": {"language": "ind"}}`), 0o600)
	cfg, _, err = Load(p)
	if err != nil || cfg.OCRLanguage() != "ind" {
		t.Fatalf("%+v %v", cfg.OCR, err)
	}
	cfg.OCR = nil
	if err := Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	if again, _, err := Load(p); err != nil || again.OCR != nil {
		t.Fatalf("the section survived a clear: %+v %v", again.OCR, err)
	}
}

// ocr-language 1.2: the file, then the variable, then the flag; an empty or
// white-space flag clears the section; an empty variable is not set.
func TestApplyOCRLanguage(t *testing.T) {
	file := base()
	file.OCR = &OCR{Language: "deu"}
	lang := func(v string) func(string) string { return env(map[string]string{"IDXR_OCR_LANGUAGE": v}) }

	for name, c := range map[string]struct {
		cfg     Config
		getenv  func(string) string
		o       Overrides
		want    string
		present bool
	}{
		"nothing set":              {base(), nil, Overrides{}, "eng", false},
		"the file":                 {file, nil, Overrides{}, "deu", true},
		"the variable":             {base(), lang("ind"), Overrides{}, "ind", true},
		"the variable, padded":     {base(), lang(" ind\n"), Overrides{}, "ind", true},
		"variable over file":       {file, lang("ind"), Overrides{}, "ind", true},
		"the flag":                 {base(), nil, Overrides{OCRLanguage: str("ind+eng")}, "ind+eng", true},
		"the flag, padded":         {base(), nil, Overrides{OCRLanguage: str("  ind+eng ")}, "ind+eng", true},
		"flag over variable":       {file, lang("ind"), Overrides{OCRLanguage: str("script/Latin+eng")}, "script/Latin+eng", true},
		"empty flag":               {file, nil, Overrides{OCRLanguage: str("")}, "eng", false},
		"white-space flag":         {file, nil, Overrides{OCRLanguage: str(" \t\n")}, "eng", false},
		"empty flag over variable": {file, lang("ind"), Overrides{OCRLanguage: str("")}, "eng", false},
		"empty flag, no section":   {base(), nil, Overrides{OCRLanguage: str("")}, "eng", false},
		"empty variable":           {file, lang(""), Overrides{}, "deu", true},
		"white-space variable":     {file, lang("  \t"), Overrides{}, "deu", true},
		// A flag that gives a good value hides a variable that does not.
		"flag over a bad variable": {base(), lang("eng+"), Overrides{OCRLanguage: str("ind")}, "ind", true},
	} {
		got, err := Apply(c.cfg, c.getenv, c.o)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got.OCRLanguage() != c.want || (got.OCR != nil) != c.present {
			t.Errorf("%s: language %q, section %+v", name, got.OCRLanguage(), got.OCR)
		}
	}
	// The configuration given to Apply is not changed through its pointer.
	if file.OCR.Language != "deu" {
		t.Fatalf("Apply changed its argument: %+v", file.OCR)
	}

	// Sources name the variable, or the flag when both are given.
	if s := Sources(lang("ind"), Overrides{}); !reflect.DeepEqual(s, []string{"IDXR_OCR_LANGUAGE"}) {
		t.Fatalf("sources %v", s)
	}
	if s := Sources(lang("ind"), Overrides{OCRLanguage: str("")}); !reflect.DeepEqual(s, []string{"--ocr-language"}) {
		t.Fatalf("sources %v", s)
	}
	if s := Sources(lang(" "), Overrides{}); len(s) != 0 {
		t.Fatalf("sources %v", s)
	}

	// An invalid value names the setting and what gave it, on one bounded
	// line, and the settings laid over are returned to be shown.
	long := "eng\x1b[2J\n" + strings.Repeat("x", 5000)
	for name, c := range map[string]struct {
		getenv func(string) string
		o      Overrides
		from   string
	}{
		"variable":           {lang("eng+"), Overrides{}, "(set by IDXR_OCR_LANGUAGE)"},
		"flag":               {nil, Overrides{OCRLanguage: str("eng+")}, "(set by --ocr-language)"},
		"flag over variable": {lang("ind"), Overrides{OCRLanguage: str("-l")}, "(set by --ocr-language)"},
		"long variable":      {lang(long), Overrides{}, "(set by IDXR_OCR_LANGUAGE)"},
		"long flag":          {nil, Overrides{OCRLanguage: str(long)}, "(set by --ocr-language)"},
	} {
		got, err := Apply(base(), c.getenv, c.o)
		if err == nil {
			t.Errorf("%s was accepted", name)
			continue
		}
		msg := err.Error()
		if !strings.HasPrefix(msg, "ocr.language ") || !strings.HasSuffix(msg, c.from) {
			t.Errorf("%s: %q", name, msg)
		}
		if len(msg) > 400 || strings.ContainsAny(msg, "\n\r\x1b") {
			t.Errorf("%s: the message is not one bounded line: %q", name, msg)
		}
		if got.OCR == nil {
			t.Errorf("%s: the value laid over is not returned", name)
		}
	}
	// A bad value in the file is not blamed on a variable that set another.
	bad := base()
	bad.OCR = &OCR{Language: "eng+"}
	if _, err := Apply(bad, env(map[string]string{"IDXR_CHAT": "local"}), Overrides{}); err == nil ||
		!strings.Contains(err.Error(), "ocr.language") || strings.Contains(err.Error(), "set by") {
		t.Fatalf("%v", err)
	}
}

// ocr-language 1.1: a section, or a language key, spelled in another letter
// case is read, and a save writes it once, under the keys this build writes,
// with the keys it does not know.
func TestOCRLanguageSaveFoldsKeyCase(t *testing.T) {
	for content, want := range map[string]map[string]any{
		`{"version": 2, "OCR": {"Language": "ind", "extra": 1}}`:                         {"language": "ind", "extra": float64(1)},
		`{"version": 2, "Ocr": {"language": "ind"}, "OCR": {"language": "deu"}}`:         {"language": "ind"},
		`{"version": 2, "OCR": {"language": "deu", "a": 1}, "ocr": {"language": "ind"}}`: {"language": "ind"},
		`{"version": 2, "ocr": {"LANGUAGE": "deu", "Language": "fra", "x": [1]}}`:        {"language": "deu", "x": []any{float64(1)}},
		`{"version": 2, "ocr": {"LANGUAGE": "deu", "language": "ind"}}`:                  {"language": "ind"},
	} {
		p := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, _, err := Load(p)
		if err != nil {
			t.Fatalf("%s: %v", content, err)
		}
		read := cfg.OCRLanguage()
		if read != want["language"] {
			t.Fatalf("%s: read %q, want %q", content, read, want["language"])
		}
		cfg.Chat.ContextTokens = 4096 // something else changes and is saved
		for range 2 {
			if err := Save(p, cfg); err != nil {
				t.Fatalf("%s: %v", content, err)
			}
			data, _ := os.ReadFile(p)
			var doc map[string]any
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			for key := range doc {
				if key != "ocr" && strings.EqualFold(key, "ocr") {
					t.Fatalf("%s: a second section %q was written:\n%s", content, key, data)
				}
			}
			if !reflect.DeepEqual(doc["ocr"], any(want)) {
				t.Fatalf("%s: the section is %v, want %v", content, doc["ocr"], want)
			}
			again, _, err := Load(p)
			if err != nil || again.OCRLanguage() != read {
				t.Fatalf("%s: read %q after a save, was %q (%v)", content, again.OCRLanguage(), read, err)
			}
		}
		// A change of language is what the file then holds, alone.
		cfg.OCR = &OCR{Language: "script/Latin"}
		if err := Save(p, cfg); err != nil {
			t.Fatal(err)
		}
		if again, _, err := Load(p); err != nil || again.OCRLanguage() != "script/Latin" {
			t.Fatalf("%s: %q %v", content, again.OCRLanguage(), err)
		}
		data, _ := os.ReadFile(p)
		if n := strings.Count(strings.ToLower(string(data)), `"language"`); n != 1 {
			t.Fatalf("%s: %d language keys after a change:\n%s", content, n, data)
		}
	}
}
