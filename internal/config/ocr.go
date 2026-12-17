package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"idxr/internal/extract"
	"idxr/internal/safetext"
)

// OCR holds the settings of the OCR fallback for scanned PDF pages. It is
// absent by default. Unlike tui and redaction it can also be set by
// IDXR_OCR_LANGUAGE and --ocr-language.
type OCR struct {
	// Language is ocr.language: the tesseract language names the pages are
	// recognized with, joined by "+", such as "ind+eng". Empty reads as
	// extract.DefaultOCRLanguage. It is written even when empty.
	Language string `json:"language"`
}

// UnmarshalJSON reads the section strictly, so that a wrong shape is refused
// by a message that names ocr.language and not by the decoder's own, which
// names a Go type. No message holds a value from the file.
//
// An absent language is the default, like an absent section. A null language
// is refused: null is not a string. A key this build does not know is left
// alone, as in every other section.
func (o *OCR) UnmarshalJSON(data []byte) error {
	var section map[string]json.RawMessage
	if !isJSON(data, '{') || json.Unmarshal(data, &section) != nil {
		return errors.New("ocr is not an object; it holds the string ocr.language")
	}
	o.Language = ""
	// The key is found whatever its letter case, as the decoder finds every
	// other key of the file. The key as this build writes it comes first;
	// among other spellings the choice is the same on every read.
	raw, ok := section["language"]
	if !ok {
		var names []string
		for name := range section {
			if strings.EqualFold(name, "language") {
				names = append(names, name)
			}
		}
		if len(names) == 0 {
			return nil
		}
		sort.Strings(names)
		raw = section[names[0]]
	}
	if !isJSON(raw, '"') || json.Unmarshal(raw, &o.Language) != nil {
		return errors.New("ocr.language is not a string of tesseract language names, such as \"ind+eng\"")
	}
	return nil
}

// normalize checks the language. An empty one is left empty, so a section
// without a value stays without it; OCRLanguage reads it as the default. An
// error names ocr.language and shows the value on one line, shortened and
// quoted: it can come from a variable of any length.
func (o *OCR) normalize() error {
	if o.Language == "" {
		return nil
	}
	if err := extract.CheckOCRLanguage(o.Language); err != nil {
		return fmt.Errorf("ocr.language %s %w; it is one to %d tesseract language names joined by +, such as ind+eng",
			strconv.Quote(safetext.Truncate(safetext.Line(o.Language), 40)), err, extract.OCRLanguageMaxNames)
	}
	return nil
}

// OCRLanguage is the effective ocr.language: the value the file, the
// environment, or a flag sets, and extract.DefaultOCRLanguage when none does.
// A value Normalize would refuse is returned as it is; the OCR fallback
// refuses it again before any program is run.
func (c Config) OCRLanguage() string {
	if c.OCR == nil || c.OCR.Language == "" {
		return extract.DefaultOCRLanguage
	}
	return c.OCR.Language
}

// setOCRLanguage reads ocr.language from a variable or a flag. An empty
// value, which only a flag can give, clears the section, so the language is
// the default again. The section is replaced, never changed in place: the
// configuration it was read into may still be in use.
func setOCRLanguage(cfg *Config, v string) error {
	if v == "" {
		cfg.OCR = nil
		return nil
	}
	cfg.OCR = &OCR{Language: v}
	return nil
}

// foldOCRSection gives the ocr section of a raw document the one key this
// build writes. A file may spell the key in another letter case, and Load
// reads it; written back beside a new "ocr" key it would stay in the file as
// a second section that is never read again. The section kept is the one
// Load uses: "ocr" itself, or else the spelling that sorts last. Its keys,
// those this build does not know included, are kept under "ocr".
func foldOCRSection(raw map[string]any) {
	var others []string
	for key := range raw {
		if key != "ocr" && strings.EqualFold(key, "ocr") {
			others = append(others, key)
		}
	}
	if len(others) == 0 {
		return
	}
	sort.Strings(others)
	if _, ok := raw["ocr"]; !ok {
		raw["ocr"] = raw[others[len(others)-1]]
	}
	for _, key := range others {
		delete(raw, key)
	}
}

// foldOCRLanguage removes, from the ocr section of a document about to be
// written, every spelling of the language key but "language", which holds
// the value in use: another spelling left beside it would never be read.
func foldOCRLanguage(doc map[string]any) {
	section, ok := doc["ocr"].(map[string]any)
	if !ok {
		return
	}
	if _, ok := section["language"]; !ok {
		return
	}
	for key := range section {
		if key != "language" && strings.EqualFold(key, "language") {
			delete(section, key)
		}
	}
}
