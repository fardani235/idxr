package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"idxr/internal/llm"
)

// SearchOverride holds the search settings one workspace sets for itself.
// It has the keys of the global search section. A text setting that is empty
// and a number that is nil are not set: the workspace inherits the global
// value. A number is a pointer so that an explicit 0, which is a value of its
// own (automatic floor, price not set), is told from a key that is absent.
//
// An override is never changed in place: a configuration is copied by value,
// and the copies share it.
type SearchOverride struct {
	Mode                     string   `json:"mode,omitempty"`
	EmbeddingBackend         string   `json:"embedding_backend,omitempty"`
	EmbeddingModel           string   `json:"embedding_model,omitempty"`
	RemoteEmbeddingModel     string   `json:"remote_embedding_model,omitempty"`
	Tokenizer                string   `json:"tokenizer,omitempty"`
	Rerank                   string   `json:"rerank,omitempty"`
	EmbeddingPricePerMillion *float64 `json:"embedding_price_per_million,omitempty"`
	MinCosine                *float64 `json:"min_cosine,omitempty"`
}

// OCROverride holds the OCR settings one workspace sets for itself. An empty
// language is not set: the workspace inherits the global one.
type OCROverride struct {
	Language string `json:"language,omitempty"`
}

// The names of the override sections of a workspace entry, as this build
// writes them.
const (
	overrideSearch = "search"
	overrideOCR    = "ocr"
)

// overrideKeys are the keys this build knows in each override section. The
// value says whether the key holds a number; the others hold a string.
var overrideKeys = map[string]map[string]bool{
	overrideSearch: {
		"mode":                        false,
		"embedding_backend":           false,
		"embedding_model":             false,
		"remote_embedding_model":      false,
		"tokenizer":                   false,
		"rerank":                      false,
		"embedding_price_per_million": true,
		"min_cosine":                  true,
	},
	overrideOCR: {
		"language": false,
	},
}

// empty reports whether the override sets nothing.
func (s *SearchOverride) empty() bool {
	return s == nil || *s == SearchOverride{}
}

// empty reports whether the override sets nothing.
func (o *OCROverride) empty() bool {
	return o == nil || o.Language == ""
}

// HasOverrides reports whether the workspace sets a search or OCR setting of
// its own.
func (w Workspace) HasOverrides() bool {
	return !w.Search.empty() || !w.OCR.empty()
}

// UnmarshalJSON reads a workspace entry. The name and the folder are read as
// every other key of the file is. The search and ocr sections are read
// strictly, so that a wrong shape is refused by a message that names the
// workspace and the setting, and never by a value the file holds:
//
//   - a section or a key that is null is refused, as null is not a value;
//   - a key is found whatever its letter case, and two spellings of one key
//     are refused rather than one of them chosen;
//   - a string key takes a string and a numeric key a number;
//   - a key this build does not know is left alone.
//
// An empty section, an empty string, and an absent key set nothing. What a
// value may be is checked by Normalize.
func (w *Workspace) UnmarshalJSON(data []byte) error {
	var plain workspaceEntry
	if err := json.Unmarshal(data, &plain); err != nil {
		return err
	}
	*w = Workspace{Name: plain.Name, Folder: plain.Folder}
	if !isJSON(data, '{') {
		return nil // null: an entry without a name, which Normalize refuses
	}
	var entry map[string]json.RawMessage
	if err := json.Unmarshal(data, &entry); err != nil {
		return err
	}
	fail := func(err error) error {
		return fmt.Errorf("workspaces: workspace %s: %w", workspaceLabel(plain.Name), err)
	}
	raw, found, err := sectionOf(entry, overrideSearch)
	if err != nil {
		return fail(err)
	}
	if found {
		texts, numbers, err := parseOverride(raw, overrideSearch)
		if err != nil {
			return fail(err)
		}
		s := &SearchOverride{
			Mode:                 texts["mode"],
			EmbeddingBackend:     texts["embedding_backend"],
			EmbeddingModel:       texts["embedding_model"],
			RemoteEmbeddingModel: texts["remote_embedding_model"],
			Tokenizer:            texts["tokenizer"],
			Rerank:               texts["rerank"],
		}
		if v, ok := numbers["embedding_price_per_million"]; ok {
			s.EmbeddingPricePerMillion = &v
		}
		if v, ok := numbers["min_cosine"]; ok {
			s.MinCosine = &v
		}
		if !s.empty() {
			w.Search = s
		}
	}
	raw, found, err = sectionOf(entry, overrideOCR)
	if err != nil {
		return fail(err)
	}
	if found {
		texts, _, err := parseOverride(raw, overrideOCR)
		if err != nil {
			return fail(err)
		}
		if o := (&OCROverride{Language: texts["language"]}); !o.empty() {
			w.OCR = o
		}
	}
	return nil
}

// workspaceEntry is the name and the folder of a workspace entry, read as
// every other key of the file is.
type workspaceEntry struct {
	Name   string `json:"name"`
	Folder string `json:"folder"`
}

// workspaceLabel is a workspace name as a message shows it: the name itself
// when it is one, and otherwise a shortened, quoted form, because it was read
// from a file and has not been checked yet.
func workspaceLabel(name string) string {
	if workspaceName.MatchString(name) {
		return name
	}
	return quoteShort(name)
}

// sectionOf finds an override section of a workspace entry whatever the
// letter case of its key. Two spellings are refused.
func sectionOf(entry map[string]json.RawMessage, section string) (raw json.RawMessage, found bool, err error) {
	var spellings []string
	for key := range entry {
		if strings.EqualFold(key, section) {
			spellings = append(spellings, key)
		}
	}
	switch len(spellings) {
	case 0:
		return nil, false, nil
	case 1:
		return entry[spellings[0]], true, nil
	}
	sort.Strings(spellings)
	return nil, false, fmt.Errorf("%s is given more than once, as %s and %s; keys are matched ignoring case",
		section, quoteShort(spellings[0]), quoteShort(spellings[1]))
}

// parseOverride reads one override section into its text and number values.
// Only keys that are set are returned: an empty string sets nothing. No
// message holds a value from the file; a key that is quoted is shortened.
func parseOverride(raw json.RawMessage, section string) (texts map[string]string, numbers map[string]float64, err error) {
	if isJSON(raw, 'n') {
		return nil, nil, fmt.Errorf("%s is null; remove it to inherit the global settings", section)
	}
	var object map[string]json.RawMessage
	if !isJSON(raw, '{') || json.Unmarshal(raw, &object) != nil {
		return nil, nil, fmt.Errorf("%s is not an object of settings", section)
	}
	known := overrideKeys[section]
	// The keys are walked in order, so the same file gives the same message.
	spellings := make([]string, 0, len(object))
	for key := range object {
		spellings = append(spellings, key)
	}
	sort.Strings(spellings)
	seen := map[string]string{}
	texts, numbers = map[string]string{}, map[string]float64{}
	for _, spelling := range spellings {
		key := strings.ToLower(spelling)
		numeric, ok := known[key]
		if !ok {
			continue // a key this build does not know is kept by Save
		}
		name := section + "." + key
		if other, dup := seen[key]; dup {
			return nil, nil, fmt.Errorf("%s is given more than once, as %s and %s; keys are matched ignoring case",
				name, quoteShort(other), quoteShort(spelling))
		}
		seen[key] = spelling
		value := object[spelling]
		switch {
		case isJSON(value, 'n'):
			return nil, nil, fmt.Errorf("%s is null; remove the key to inherit the global setting", name)
		case numeric:
			n, err := overrideNumber(value)
			if err != nil {
				return nil, nil, fmt.Errorf("%s is not a number", name)
			}
			numbers[key] = n
		default:
			var text string
			if !isJSON(value, '"') || json.Unmarshal(value, &text) != nil {
				return nil, nil, fmt.Errorf("%s is not a string", name)
			}
			if text != "" {
				texts[key] = text
			}
		}
	}
	return texts, numbers, nil
}

// overrideNumber reads a JSON number. A string that holds a number is not
// one, and neither is a number too large for the setting's type.
func overrideNumber(raw json.RawMessage) (float64, error) {
	if !isJSON(raw, '-') && !startsWithDigit(raw) {
		return 0, errors.New("not a number")
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0, err
	}
	return strconv.ParseFloat(n.String(), 64)
}

func startsWithDigit(raw json.RawMessage) bool {
	for _, c := range raw {
		switch c {
		case ' ', '\t', '\r', '\n':
			continue
		}
		return c >= '0' && c <= '9'
	}
	return false
}

// normalizeOverrides checks the workspace's overrides by the rules of the
// global settings they replace, and drops an override that sets nothing. The
// entry is given new override values, never changed ones: the old ones may
// be shared with another copy of the configuration. An error names the
// setting; the caller names the workspace.
func (w *Workspace) normalizeOverrides() error {
	if w.Search.empty() {
		w.Search = nil
	} else {
		s := *w.Search
		for _, f := range []struct {
			key   string
			value *string
			check func(string) error
		}{
			{"search.mode", &s.Mode, checkSearchModeOverride},
			{"search.embedding_backend", &s.EmbeddingBackend, checkEmbeddingBackendOverride},
			{"search.embedding_model", &s.EmbeddingModel, checkEmbeddingModel},
			{"search.remote_embedding_model", &s.RemoteEmbeddingModel, checkRemoteEmbeddingModel},
			{"search.tokenizer", &s.Tokenizer, func(v string) error {
				_, err := checkTokenizer(v)
				return err
			}},
			{"search.rerank", &s.Rerank, checkRerank},
		} {
			if *f.value == "" {
				continue
			}
			if strings.TrimSpace(*f.value) == "" {
				return fmt.Errorf("%s holds only white space; remove the key to inherit the global setting", f.key)
			}
			if err := f.check(*f.value); err != nil {
				return err
			}
		}
		if p := s.EmbeddingPricePerMillion; p != nil {
			if err := checkEmbeddingPrice(*p); err != nil {
				return err
			}
			s.EmbeddingPricePerMillion = plainZero(p)
		}
		if m := s.MinCosine; m != nil {
			if err := checkMinCosine(*m); err != nil {
				return err
			}
			s.MinCosine = plainZero(m)
		}
		w.Search = &s
	}
	if w.OCR.empty() {
		w.OCR = nil
	} else {
		if strings.TrimSpace(w.OCR.Language) == "" {
			return errors.New("ocr.language holds only white space; remove the key to inherit the global setting")
		}
		if err := (&OCR{Language: w.OCR.Language}).normalize(); err != nil {
			return err
		}
	}
	return nil
}

// plainZero is p, or a new zero when p is the negative zero: it is written
// as 0, like the global setting.
func plainZero(p *float64) *float64 {
	if *p == 0 {
		zero := 0.0
		return &zero
	}
	return p
}

// withOverrides is c with the search and OCR overrides of w laid over the
// top-level settings. The workspace list is left as it is stored, and c's
// own sections are not changed: the OCR section is replaced, not written
// into.
func (c Config) withOverrides(w Workspace) Config {
	if s := w.Search; s != nil {
		for _, f := range []struct {
			from string
			to   *string
		}{
			{s.Mode, &c.Search.Mode},
			{s.EmbeddingBackend, &c.Search.EmbeddingBackend},
			{s.EmbeddingModel, &c.Search.EmbeddingModel},
			{s.RemoteEmbeddingModel, &c.Search.RemoteEmbeddingModel},
			{s.Tokenizer, &c.Search.Tokenizer},
			{s.Rerank, &c.Search.Rerank},
		} {
			if f.from != "" {
				*f.to = f.from
			}
		}
		if s.EmbeddingPricePerMillion != nil {
			c.Search.EmbeddingPricePerMillion = *s.EmbeddingPricePerMillion
		}
		if s.MinCosine != nil {
			c.Search.MinCosine = *s.MinCosine
		}
	}
	if o := w.OCR; o != nil && o.Language != "" {
		c.OCR = &OCR{Language: o.Language}
	}
	return c
}

// Effective returns the settings the workspace of this run uses: c with the
// search and OCR overrides of the selected workspace, or of the active one
// when a run selected none, laid over the global settings. It is the one
// place a workspace's overrides are applied.
//
// c must hold the global settings as the file stores them. The result is for
// running and for showing, and is never saved: it would write a workspace's
// values into the global sections. A run that was given a folder of its own
// does not call this; it uses the global settings.
//
// Nothing c points to is changed, and the workspace list of the result is
// the stored one.
func (c Config) Effective() Config {
	if w := c.SelectedWorkspace(); w != nil {
		return c.withOverrides(*w)
	}
	return c
}

// checkWorkspaceEndpoints refuses a workspace whose overrides bring the
// remote endpoint into use while its address is not usable, as Normalize
// refuses global settings that do. Normalize cannot do this itself: it also
// checks settings the environment was laid over, and a workspace's overrides
// are below the environment.
func (c Config) checkWorkspaceEndpoints() error {
	if c.UsesRemote() {
		return nil // Normalize has checked the address
	}
	for _, w := range c.Workspaces {
		if !c.withOverrides(w).UsesRemote() {
			continue
		}
		if _, err := llm.CheckRemoteURL(c.Remote.URL); err != nil {
			return fmt.Errorf("workspaces: workspace %s: remote.url: %w", workspaceLabel(w.Name), err)
		}
	}
	return nil
}

// mergeWorkspaceEntry lays a workspace entry this build wrote over the entry
// the file held. Keys this build does not know are kept, at both levels. In
// the search and ocr sections the keys this build knows come from known
// only, whatever letter case the file spelled them or the section in: a key
// that was cleared or is empty is not written back, and a section that is
// left with no key is not written at all.
func mergeWorkspaceEntry(existing, known map[string]any) map[string]any {
	out := merge(existing, known)
	for section, keys := range overrideKeys {
		kept := map[string]any{}
		// The section the file used is the one Load reads: the spelling this
		// build writes, or else the one that sorts last.
		var spellings []string
		for key := range existing {
			if strings.EqualFold(key, section) {
				spellings = append(spellings, key)
			}
		}
		sort.Strings(spellings)
		for _, spelling := range spellings {
			if spelling != section {
				delete(out, spelling)
			}
		}
		var old map[string]any
		if m, ok := existing[section].(map[string]any); ok {
			old = m
		} else if n := len(spellings); n > 0 {
			old, _ = existing[spellings[n-1]].(map[string]any)
		}
		for key, value := range old {
			if _, isKnown := keys[strings.ToLower(key)]; !isKnown {
				kept[key] = value
			}
		}
		if now, ok := known[section].(map[string]any); ok {
			for key, value := range now {
				kept[key] = value
			}
		}
		if len(kept) == 0 {
			delete(out, section)
		} else {
			out[section] = kept
		}
	}
	return out
}
