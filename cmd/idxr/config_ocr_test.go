package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"idxr/internal/config"
)

// ocrRow is the ocr line of the text form of the settings.
func ocrRow(t *testing.T, stdout string) string {
	t.Helper()
	for _, line := range strings.Split(stdout, "\n") {
		if strings.HasPrefix(line, "ocr ") {
			return line
		}
	}
	t.Fatalf("no ocr row in:\n%s", stdout)
	return ""
}

// ocrOf is the ocr member of the config object of a JSON document, and
// whether it has one.
func ocrOf(t *testing.T, stdout string) (any, bool) {
	t.Helper()
	doc, _ := document(t, stdout)
	cfg, ok := doc["config"].(map[string]any)
	if !ok {
		t.Fatalf("the document holds no config: %s", stdout)
	}
	v, ok := cfg["ocr"]
	return v, ok
}

// fileOCR is the ocr member of the configuration file, and whether it has
// one.
func fileOCR(t *testing.T, path string) (any, bool) {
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

// ocr-language 3.1: the ocr row shows the effective language, marked when
// none is set, and the document holds the section exactly when the effective
// configuration does.
func TestConfigShowsTheOCRLanguage(t *testing.T) {
	d := newDesk(t)

	// No section: the default, marked, and no member in the document.
	d.configure(nil)
	r := d.run("config")
	wantStatus(t, r, exitOK)
	if got := ocrRow(t, r.stdout); got != "ocr            language eng (default)" {
		t.Fatalf("%q", got)
	}
	if v, ok := ocrOf(t, d.run("config", "--json").stdout); ok {
		t.Fatalf("the document shows a section the file does not hold: %v", v)
	}

	// An empty section, or an empty value: the default, and the section in
	// the document with an empty language.
	for _, section := range []string{`{}`, `{"language": ""}`} {
		if err := os.WriteFile(d.cfgPath, []byte(`{"version": 2, "workspaces": [{"name": "default", "folder": `+
			string(mustJSON(t, d.notes))+`}], "active": "default", "ocr": `+section+`}`), 0o600); err != nil {
			t.Fatal(err)
		}
		r = d.run("config")
		wantStatus(t, r, exitOK)
		if got := ocrRow(t, r.stdout); got != "ocr            language eng (default)" {
			t.Fatalf("%s: %q", section, got)
		}
		v, ok := ocrOf(t, d.run("config", "--json").stdout)
		if m, _ := v.(map[string]any); !ok || len(m) != 1 || m["language"] != "" {
			t.Fatalf("%s: document %v %v", section, v, ok)
		}
	}
	// A null section is no section.
	if err := os.WriteFile(d.cfgPath, []byte(`{"version": 2, "workspaces": [{"name": "default", "folder": `+
		string(mustJSON(t, d.notes))+`}], "active": "default", "ocr": null}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if v, ok := ocrOf(t, d.run("config", "--json").stdout); ok {
		t.Fatalf("a null section is shown: %v", v)
	}

	// A language in the file.
	for _, lang := range []string{"ind+eng", "script/Latin+eng"} {
		d.configure(func(c *config.Config) { c.OCR = &config.OCR{Language: lang} })
		r = d.run("config")
		wantStatus(t, r, exitOK)
		if got := ocrRow(t, r.stdout); got != "ocr            language "+lang {
			t.Fatalf("%q", got)
		}
		if strings.Contains(r.stdout, "overrides") {
			t.Fatalf("a file value is listed as an override:\n%s", r.stdout)
		}
		v, _ := ocrOf(t, d.run("config", "--json").stdout)
		if m, _ := v.(map[string]any); len(m) != 1 || m["language"] != lang {
			t.Fatalf("document %v", v)
		}
	}

	// A flag, a variable, and the flag over the variable: shown without the
	// mark, named as the source, and nothing is written.
	d.configure(nil)
	before, _ := os.ReadFile(d.cfgPath)
	for _, c := range []struct {
		environ map[string]string
		args    []string
		lang    string
		source  string
	}{
		{nil, []string{"--ocr-language", "ind"}, "ind", "--ocr-language"},
		{map[string]string{"IDXR_OCR_LANGUAGE": "ind"}, nil, "ind", "IDXR_OCR_LANGUAGE"},
		{map[string]string{"IDXR_OCR_LANGUAGE": "ind"}, []string{"--ocr-language", "ind+eng"}, "ind+eng", "--ocr-language"},
		{nil, []string{"--ocr-language", "eng"}, "eng", "--ocr-language"},
	} {
		d.environ = c.environ
		r = d.run(append([]string{"config"}, c.args...)...)
		wantStatus(t, r, exitOK)
		if got := ocrRow(t, r.stdout); got != "ocr            language "+c.lang {
			t.Fatalf("%v %v: %q", c.environ, c.args, got)
		}
		if !strings.Contains(r.stdout, "\noverrides      "+c.source+"\n") {
			t.Fatalf("%v %v: the source is not named:\n%s", c.environ, c.args, r.stdout)
		}
		v, _ := ocrOf(t, d.run(append([]string{"config", "--json"}, c.args...)...).stdout)
		if m, _ := v.(map[string]any); len(m) != 1 || m["language"] != c.lang {
			t.Fatalf("%v %v: document %v", c.environ, c.args, v)
		}
	}
	d.environ = nil
	if after, _ := os.ReadFile(d.cfgPath); string(after) != string(before) {
		t.Fatal("idxr config wrote the file")
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// ocr-language 1.1, 1.2, 3.1: config set writes the language, keeps it and
// the keys it does not know through an unrelated write, and removes the
// section for an empty flag, the first time and again.
func TestConfigSetOCRLanguage(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)

	r := d.run("config", "set", "--ocr-language", "ind+eng")
	wantStatus(t, r, exitOK)
	if got := ocrRow(t, r.stdout); got != "ocr            language ind+eng" {
		t.Fatalf("%q", got)
	}
	if v, _ := fileOCR(t, d.cfgPath); v.(map[string]any)["language"] != "ind+eng" {
		t.Fatalf("file %v", v)
	}
	if data, _ := os.ReadFile(d.cfgPath); !strings.Contains(string(data), `"version": 2`) {
		t.Fatalf("the configuration version moved:\n%s", data)
	}

	// A key this build does not know sits in the section; an unrelated
	// write keeps the language and the key.
	data, _ := os.ReadFile(d.cfgPath)
	edited := strings.Replace(string(data), `"language": "ind+eng"`, `"language": "ind+eng", "future": [1, 2]`, 1)
	if edited == string(data) {
		t.Fatalf("the section is not where it was expected:\n%s", data)
	}
	if err := os.WriteFile(d.cfgPath, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, d.run("config", "set", "--context-tokens", "4096"), exitOK)
	v, _ := fileOCR(t, d.cfgPath)
	if m := v.(map[string]any); m["language"] != "ind+eng" || m["future"] == nil {
		t.Fatalf("an unrelated write changed the section: %v", v)
	}
	if got := ocrRow(t, d.run("config").stdout); got != "ocr            language ind+eng" {
		t.Fatalf("%q", got)
	}

	// The variable is written too, as every setting given that way is.
	d.environ = map[string]string{"IDXR_OCR_LANGUAGE": "script/Latin"}
	wantStatus(t, d.run("config", "set"), exitOK)
	d.environ = nil
	v, _ = fileOCR(t, d.cfgPath)
	if m := v.(map[string]any); m["language"] != "script/Latin" || m["future"] == nil {
		t.Fatalf("file %v", v)
	}

	// An empty flag, then a flag of white space, clears the section: the
	// key is gone, the language is the default, and the document has no
	// member. Clearing what is already clear is not an error.
	for _, empty := range []string{"", "  \t"} {
		for _, form := range [][]string{{"config", "set", "--ocr-language", empty}, {"config", "set", "--json", "--ocr-language", empty}} {
			r = d.run(form...)
			wantStatus(t, r, exitOK)
			if v, ok := fileOCR(t, d.cfgPath); ok {
				t.Fatalf("%q: the section is still in the file: %v", form, v)
			}
			if wantsJSON(form) {
				if v, ok := ocrOf(t, r.stdout); ok {
					t.Fatalf("%q: the document holds %v", form, v)
				}
			} else if got := ocrRow(t, r.stdout); got != "ocr            language eng (default)" {
				t.Fatalf("%q: %q", form, got)
			}
		}
		// Set again for the next way of clearing.
		wantStatus(t, d.run("config", "set", "--ocr-language", "ind"), exitOK)
	}
	// An empty flag also wins over the variable, for the run and the file.
	d.environ = map[string]string{"IDXR_OCR_LANGUAGE": "deu"}
	r = d.run("config", "set", "--ocr-language", "")
	wantStatus(t, r, exitOK)
	d.environ = nil
	if _, ok := fileOCR(t, d.cfgPath); ok {
		t.Fatal("the variable was written over an empty flag")
	}
	// The other settings survived all of it.
	cfg, _, err := config.Load(d.cfgPath)
	if err != nil || cfg.Chat.ContextTokens != 4096 || cfg.OCR != nil {
		t.Fatalf("%+v %v", cfg, err)
	}
}

// ocr-language 3.1: an invalid language in the file fails like any other
// invalid setting, and one from a flag or a variable is refused naming the
// setting and its source; nothing is written.
func TestConfigRefusesAnInvalidOCRLanguage(t *testing.T) {
	d := newDesk(t)
	d.configure(nil) // the directory of the file
	for _, section := range []string{`{"language": "eng+"}`, `{"language": null}`, `"eng"`, `{"language": "-l"}`, `{"language": "../x"}`} {
		content := `{"version": 2, "ocr": ` + section + `}`
		if err := os.WriteFile(d.cfgPath, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, sub := range [][]string{{"config"}, {"config", "set", "--context-tokens", "4096"}, {"config", "--ocr-language", "ind"}} {
			r := d.run(sub...)
			wantStatus(t, r, exitFailure)
			if !strings.Contains(r.stderr, "ocr.language") || r.stdout != "" {
				t.Fatalf("%s %q: %q %q", section, sub, r.stdout, r.stderr)
			}
			r = d.run(append(sub, "--json")...)
			wantStatus(t, r, exitFailure)
			doc, _ := document(t, r.stdout)
			problems, _ := doc["problems"].([]any)
			if msg, _ := doc["error"].(string); !strings.Contains(msg, "ocr.language") || doc["config"] != nil ||
				doc["problems"] == nil || len(problems) != 0 || doc["ok"] != false {
				t.Fatalf("%s %q: document %s", section, sub, r.stdout)
			}
		}
		if data, _ := os.ReadFile(d.cfgPath); string(data) != content {
			t.Fatalf("%s: the file was replaced:\n%s", section, data)
		}
	}

	d.configure(func(c *config.Config) { c.OCR = &config.OCR{Language: "ind"} })
	before, _ := os.ReadFile(d.cfgPath)
	for _, c := range []struct {
		environ map[string]string
		args    []string
		source  string
	}{
		{nil, []string{"--ocr-language", "eng+"}, "(set by --ocr-language)"},
		{map[string]string{"IDXR_OCR_LANGUAGE": "eng+"}, nil, "(set by IDXR_OCR_LANGUAGE)"},
		{map[string]string{"IDXR_OCR_LANGUAGE": "deu"}, []string{"--ocr-language", "--psm"}, "(set by --ocr-language)"},
		{nil, []string{"--ocr-language=-l"}, "(set by --ocr-language)"},
		{nil, []string{"--ocr-language", "../../etc/passwd"}, "(set by --ocr-language)"},
	} {
		d.environ = c.environ
		for _, sub := range [][]string{{"config"}, {"config", "set"}} {
			r := d.run(append(sub, c.args...)...)
			wantStatus(t, r, exitFailure)
			if !strings.Contains(r.stderr, "idxr: ocr.language ") || !strings.Contains(r.stderr, c.source) {
				t.Fatalf("%v %q %q: %q", c.environ, sub, c.args, r.stderr)
			}
			r = d.run(append(append(sub, "--json"), c.args...)...)
			wantStatus(t, r, exitFailure)
			doc, _ := document(t, r.stdout)
			problems, _ := doc["problems"].([]any)
			if len(problems) != 1 || !strings.Contains(problems[0].(string), "ocr.language") ||
				!strings.Contains(problems[0].(string), c.source) || doc["written"] != false {
				t.Fatalf("%v %q %q: document %s", c.environ, sub, c.args, r.stdout)
			}
		}
	}
	d.environ = nil
	if after, _ := os.ReadFile(d.cfgPath); string(after) != string(before) {
		t.Fatal("a refused value was written")
	}
}

// ocr-language 3.1: a long invalid value, with control characters, is shown
// bounded and on one line on both streams, and the whole of it is on neither.
func TestConfigBoundsAnInvalidOCRLanguage(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	long := "eng\x1b[2J\r\nidxr: forged line\x07 " + strings.Repeat("A", 20000) + "\nok"
	for _, c := range []struct {
		environ map[string]string
		args    []string
	}{
		{nil, []string{"config", "--ocr-language", long}},
		{nil, []string{"config", "set", "--ocr-language", long}},
		{map[string]string{"IDXR_OCR_LANGUAGE": long}, []string{"config"}},
	} {
		d.environ = c.environ
		r := d.run(c.args...)
		wantStatus(t, r, exitFailure)
		for name, stream := range map[string]string{"stdout": r.stdout, "stderr": r.stderr} {
			if strings.Contains(stream, strings.Repeat("A", 200)) {
				t.Errorf("%s holds the long value: %d bytes", name, len(stream))
			}
			if strings.ContainsAny(stream, "\x1b\x07\r") {
				t.Errorf("%s holds a raw control character: %q", name, stream)
			}
			if len(stream) > 4096 {
				t.Errorf("%s is %d bytes", name, len(stream))
			}
		}
		row := ocrRow(t, r.stdout)
		if len(row) > 300 || !strings.HasPrefix(row, "ocr            language eng") || strings.Contains(row, "(default)") {
			t.Errorf("row %q", row)
		}
		// The value forged no line of either stream.
		for _, line := range strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n") {
			if line == "ok" || strings.HasPrefix(line, "idxr:") {
				t.Errorf("a forged line of standard output: %q", line)
			}
		}
		lines := strings.Split(strings.TrimSuffix(r.stderr, "\n"), "\n")
		if len(lines) != 1 || !strings.HasPrefix(lines[0], "idxr: ocr.language ") {
			t.Errorf("standard error: %q", r.stderr)
		}
	}
	d.environ = nil
	if _, ok := fileOCR(t, d.cfgPath); ok {
		t.Fatal("a refused value was written")
	}
}
