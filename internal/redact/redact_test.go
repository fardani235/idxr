package redact_test

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"idxr/internal/redact"
)

// The values below are made up, and each is assembled from pieces so that no
// line of this file holds something a secret scanner would report.
var (
	awsKey     = "AKIA" + "IOSFODNN7EXAMPLE"
	awsTempKey = "ASIA" + "Y34FZKBOKMUTVV7A"
	githubKey  = "gh" + "p_" + "16C7e42F292c6912E7710c838347Ae178B4a"
	githubPat  = "github" + "_pat_" + "11ABCDEFG0aBcDeFgHiJkL_mNoPqRsTuVwXyZ0123456789abcdefghijklmnopqrstuvwxyzABCDEFG"
	slackKey   = "xox" + "b-" + "2488012345-2500123456789-AbCdEfGhIjKlMnOpQrStUvWx"
	slackApp   = "xapp" + "-1-" + "A02ABCDEFGH-2500123456789-0a1b2c3d4e5f"
	slackHook  = "https://hooks.slack" + ".com/services/" + "T00000000/B00000000/XXXXXXXXXXXXXXXXXXXXXXXX"
	googleKey  = "AIza" + "SyDaGmWKa4JsXZ-HjGw7ISLn_3namBGewQe"
	stripeKey  = "sk" + "_live_" + "4eC39HqLyjWDarjtT1zdp7dc"
	stripeRK   = "rk" + "_live_" + "51H8abcDEFghiJKLmnoPQRst"
	modelKey   = "sk" + "-proj-" + "abcDEF123456ghiJKL789012mnoPQR"
	jwt        = "eyJ" + "hbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9" + "." + "eyJ" + "zdWIiOiIxMjM0NTY3ODkwIn0" + "." + "dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"
	bearer     = "mF_9.B5f-4.1JqM"
	basic      = "QWxhZGRpbjpvcGVuIHNlc2FtZQ=="
	hex32      = "9f86d081884c7d659a2feaa0c55ad015"
	base64x32  = "kJ8sLmQ2xV7nB4pR9tYwZ3cF6hD1gA5e"
	pemBody    = "MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7VJTUt9Us8cKj\n" +
		"MzEfYyjiWA4R4/M2bS1GB4t7NXp98C3SC6dVMvDuictGeurT8jNbvJZHtCSuYEvu\n" +
		"NMoSfm76oqFvAp8Gy0iz5sxjZmSnXyCdPEovGhLa0VzMaQ8s+CLOyS56YyCFGeJZ\n" +
		"qgtzJ6GR3eqoYSW9b9UMvkBpZODSctWSNGj3P7jRFDurwzQ=\n"
	pemBlock = "-----BEGIN " + "RSA PRIVATE KEY-----\n" + pemBody + "-----END " + "RSA PRIVATE KEY-----"
)

func mustNew(t *testing.T, allow ...string) *redact.Redactor {
	t.Helper()
	r, err := redact.New(allow)
	if err != nil {
		t.Fatalf("New(%d patterns): %v", len(allow), err)
	}
	return r
}

// TestKeyFamilies checks that each known shape is replaced as a whole, once,
// and that the text around it is kept.
func TestKeyFamilies(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"aws access key", "key " + awsKey + " ok", "key [redacted] ok"},
		{"aws temporary key", "(" + awsTempKey + ")", "([redacted])"},
		{"github token", "token: " + githubKey + ".", "token: [redacted]."},
		{"github fine-grained", "pat " + githubPat + " end", "pat [redacted] end"},
		{"slack bot token", "slack " + slackKey + " end", "slack [redacted] end"},
		{"slack app token", "slack " + slackApp + " end", "slack [redacted] end"},
		{"slack webhook", "post to " + slackHook + " now", "post to [redacted] now"},
		{"google api key", "g " + googleKey + " end", "g [redacted] end"},
		{"stripe live key", "s " + stripeKey + " end", "s [redacted] end"},
		{"stripe restricted key", "s " + stripeRK + " end", "s [redacted] end"},
		{"sk- key", "m " + modelKey + " end", "m [redacted] end"},
		{"json web token", "jwt " + jwt + " end", "jwt [redacted] end"},
		{"bearer", "Authorization: Bearer " + bearer + "\nnext", "Authorization: Bearer [redacted]\nnext"},
		{"basic", "Authorization: Basic " + basic + "\nnext", "Authorization: Basic [redacted]\nnext"},
		{"bearer in a shell argument", `curl -H 'Authorization: Bearer ` + bearer + `' x`, `curl -H 'Authorization: Bearer [redacted]' x`},
		{"bearer in json", `{"Authorization": "Bearer ` + bearer + `"}`, `{"Authorization": "Bearer [redacted]"}`},
		{"proxy authorization, lower case", "proxy-authorization: basic " + basic, "proxy-authorization: basic [redacted]"},
		{"private key block", "before\n" + pemBlock + "\nafter", "before\n[redacted]\nafter"},
		{"hex value", "sha " + hex32 + " end", "sha [redacted] end"},
		{"base64 value", "v " + base64x32 + " end", "v [redacted] end"},
		{"a heading", "Deploy > Keys > " + githubKey, "Deploy > Keys > [redacted]"},
	}
	r := mustNew(t)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, n := r.Redact(c.in)
			if got != c.want || n != 1 {
				t.Fatalf("Redact = %q, %d; want %q, 1", got, n, c.want)
			}
		})
	}
}

// TestPrivateKeyBlocks checks the forms a key block reaches a passage in:
// whole, in a JSON string, and cut at either end by the chunker.
func TestPrivateKeyBlocks(t *testing.T) {
	r := mustNew(t)
	t.Run("kinds", func(t *testing.T) {
		for _, label := range []string{"PRIVATE KEY", "EC PRIVATE KEY", "OPENSSH PRIVATE KEY", "ENCRYPTED PRIVATE KEY", "PGP PRIVATE KEY BLOCK"} {
			in := "a\n-----BEGIN " + label + "-----\n" + pemBody + "-----END " + label + "-----\nb"
			if got, n := r.Redact(in); got != "a\n[redacted]\nb" || n != 1 {
				t.Errorf("%s: %q, %d", label, got, n)
			}
		}
	})
	t.Run("escaped line breaks", func(t *testing.T) {
		body := strings.ReplaceAll(pemBody, "\n", `\n`)
		in := `{"private_key": "-----BEGIN ` + `PRIVATE KEY-----\n` + body + `-----END ` + `PRIVATE KEY-----\n", "id": 1}`
		got, n := r.Redact(in)
		if got != `{"private_key": "[redacted]\n", "id": 1}` || n != 1 {
			t.Fatalf("%q, %d", got, n)
		}
	})
	t.Run("no end line", func(t *testing.T) {
		// The passage ends inside the block, on a line too short for the
		// high-entropy rule.
		in := "note\n-----BEGIN " + "RSA PRIVATE KEY-----\nProc-Type: 4,ENCRYPTED\n\n" + pemBody[:150]
		got, n := r.Redact(in)
		if got != "note\n[redacted]" || n != 1 {
			t.Fatalf("%q, %d", got, n)
		}
	})
	t.Run("no end line, escaped", func(t *testing.T) {
		in := `"-----BEGIN ` + `PRIVATE KEY-----\n` + strings.ReplaceAll(pemBody[:150], "\n", `\n`)
		if got, n := r.Redact(in); got != `"[redacted]` || n != 1 {
			t.Fatalf("%q, %d", got, n)
		}
	})
	t.Run("no begin line", func(t *testing.T) {
		// The passage starts inside the block: the last, short line of the
		// key must go with the rest.
		lines := strings.SplitAfter(pemBody, "\n")
		tail := lines[2] + lines[3]
		in := tail + "-----END " + "RSA PRIVATE KEY-----\nafter"
		got, n := r.Redact(in)
		if got != "[redacted]\nafter" || n != 1 {
			t.Fatalf("%q, %d", got, n)
		}
	})
	t.Run("a public key is not one", func(t *testing.T) {
		in := "-----BEGIN PUBLIC KEY-----\nshort\n-----END PUBLIC KEY-----"
		if got, n := r.Redact(in); got != in || n != 0 {
			t.Fatalf("%q, %d", got, n)
		}
	})
}

// TestHighEntropyRule checks the edges of the rule: the length, the letter
// and the digit, and the entropy.
func TestHighEntropyRule(t *testing.T) {
	r := mustNew(t)
	cases := []struct {
		name string
		in   string
		hit  bool
	}{
		{"31 bytes", hex32[:31], false},
		{"32 bytes", hex32, true},
		{"33 bytes", hex32 + "a", true},
		{"letters only", "abcdefghijklmnopqrstuvwxyzABCDEFGH", false},
		{"digits only", "31415926535897932384626433832795028841971", false},
		{"low entropy", strings.Repeat("a1", 20), false},
		{"low entropy, four symbols", strings.Repeat("ab12", 10), false},
		{"url-safe base64", "kJ8sLmQ2xV7n-4pR9tYwZ3cF6hD1_A5eQ", true},
		{"standard base64 with padding", "kJ8sLmQ2xV7n+4pR9tYwZ3cF6hD1/A5eQ==", true},
		{"a run broken by a dot", hex32[:20] + "." + hex32[:20], false},
		{"a run broken by a space", hex32[:20] + " " + hex32[:20], false},
		{"a run broken by a line break", hex32[:20] + "\n" + hex32[:20], false},
		{"a run broken by a tag", hex32[:20] + "<" + hex32[:20], false},
		{"a run broken by a letter of another script", hex32[:20] + "é" + hex32[:20], false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := "x " + c.in + " y"
			got, n := r.Redact(in)
			switch {
			case c.hit && (got != "x [redacted] y" || n != 1):
				t.Fatalf("not replaced: %q, %d", got, n)
			case !c.hit && (got != in || n != 0):
				t.Fatalf("replaced: %q, %d", got, n)
			}
		})
	}
}

// TestCandidateIsTheWholeRun checks that a run is replaced whole, with what
// is joined to the value.
func TestCandidateIsTheWholeRun(t *testing.T) {
	r := mustNew(t)
	got, n := r.Redact("export API_SECRET=" + base64x32 + " # x")
	if got != "export [redacted] # x" || n != 1 {
		t.Fatalf("%q, %d", got, n)
	}
}

// TestOrdinaryText checks that prose, code, and short identifiers pass.
func TestOrdinaryText(t *testing.T) {
	r := mustNew(t)
	for _, in := range []string{
		"",
		"short",
		"The quick brown fox jumps over the lazy dog, 42 times, on 2026-12-16.",
		"We decided the price floor on page 12; see notes/pricing.md lines 14-38.",
		"func (r *Redactor) Redact(text string) (out string, replaced int) { return }",
		"Authorization: Bearer <token>",
		"Authorization: Bearer $TOKEN",
		"Authorization: Basic auth is the scheme the proxy asks for.",
		"Send the header Authorization: Bearer token with each call.",
		"sk-short and ghp_short and AIzaShort and xoxb-1 are not keys",
		"a risk-management-and-compliance-review is due",
		"id 550e8400-e29b-41d4-a716-446655440000x"[:28],
		"the placeholder [redacted] is already here",
		"Pokémon naïve façade — résumé, 日本語のテキスト, ελληνικά",
	} {
		if got, n := r.Redact(in); got != in || n != 0 {
			t.Errorf("Redact(%q) = %q, %d; want it unchanged", in, got, n)
		}
	}
}

// TestSeveralValues checks the count, the placeholder, and the order.
func TestSeveralValues(t *testing.T) {
	r := mustNew(t)
	in := "a " + awsKey + " b " + githubKey + " c " + hex32 + " d"
	got, marks := r.RedactMarked(in)
	if got != "a [redacted] b [redacted] c [redacted] d" {
		t.Fatalf("%q", got)
	}
	if fmt.Sprint(marks) != "[2 15 28]" {
		t.Fatalf("marks %v", marks)
	}
	for _, m := range marks {
		if got[m:m+len(redact.Placeholder)] != redact.Placeholder {
			t.Fatalf("mark %d is not at a placeholder", m)
		}
	}
	if _, n := r.Redact(in); n != 3 {
		t.Fatalf("count %d", n)
	}
}

// TestMarksIgnoreAPlaceholderInTheText checks that the placeholder text a
// passage already holds is not reported as a replacement.
func TestMarksIgnoreAPlaceholderInTheText(t *testing.T) {
	r := mustNew(t)
	got, marks := r.RedactMarked("password [redacted] and " + awsKey)
	if got != "password [redacted] and [redacted]" || fmt.Sprint(marks) != "[24]" {
		t.Fatalf("%q %v", got, marks)
	}
}

// TestOverlap checks that candidates of several rules over the same text
// are one replacement, and that nothing of either is left.
func TestOverlap(t *testing.T) {
	r := mustNew(t)
	t.Run("same span", func(t *testing.T) {
		// The token is a prefixed key and a high-entropy run at once.
		if got, n := r.Redact("t " + githubKey + " e"); got != "t [redacted] e" || n != 1 {
			t.Fatalf("%q, %d", got, n)
		}
	})
	t.Run("the run starts earlier and holds the key", func(t *testing.T) {
		if got, n := r.Redact("GITHUB_TOKEN=" + githubKey + " e"); got != "[redacted] e" || n != 1 {
			t.Fatalf("%q, %d", got, n)
		}
	})
	t.Run("the later candidate reaches further", func(t *testing.T) {
		// The run "session_token_value_0001=eyJ…" ends at the token's first
		// dot; the token goes on. Its payload and signature are too short for
		// the high-entropy rule, so only the grown span removes them.
		short := "eyJ" + "hbGciOiJIUzI1NiJ9" + "." + "eyJ" + "zdWIiOiIxIn0" + "." + "c2lnbmF0dXJl"
		got, n := r.Redact("session_token_value_0001=" + short + " e")
		if got != "[redacted] e" || n != 1 {
			t.Fatalf("%q, %d", got, n)
		}
	})
	t.Run("key and value of an authorization header", func(t *testing.T) {
		got, n := r.Redact("Authorization: Bearer " + jwt)
		if got != "Authorization: Bearer [redacted]" || n != 1 {
			t.Fatalf("%q, %d", got, n)
		}
	})
	t.Run("a key inside a block", func(t *testing.T) {
		in := "-----BEGIN " + "PRIVATE KEY-----\n" + awsKey + "\n" + hex32 + "\n-----END " + "PRIVATE KEY-----"
		if got, n := r.Redact(in); got != "[redacted]" || n != 1 {
			t.Fatalf("%q, %d", got, n)
		}
	})
	t.Run("neighbours are separate", func(t *testing.T) {
		if got, n := r.Redact(awsKey + " " + awsTempKey); got != "[redacted] [redacted]" || n != 2 {
			t.Fatalf("%q, %d", got, n)
		}
	})
}

// TestAllowlist checks that a pattern keeps a candidate only when it matches
// the whole of it.
func TestAllowlist(t *testing.T) {
	t.Run("a known-safe example is kept", func(t *testing.T) {
		r := mustNew(t, `AKIAIOSFODNN7EXAMPLE`)
		in := "docs use " + awsKey + " and prod uses " + awsTempKey
		got, n := r.Redact(in)
		if got != "docs use "+awsKey+" and prod uses [redacted]" || n != 1 {
			t.Fatalf("%q, %d", got, n)
		}
	})
	t.Run("a partial match does not keep", func(t *testing.T) {
		for _, p := range []string{`AKIA`, `AKIAIOSFODNN7`, `EXAMPLE`, `^AKIA`, `EXAMPLE$`, `[A-Z]{4}`, `.`} {
			r := mustNew(t, p)
			if got, n := r.Redact(awsKey); got != "[redacted]" || n != 1 {
				t.Errorf("pattern %q kept the key: %q, %d", p, got, n)
			}
		}
	})
	t.Run("alternatives are tried as a whole", func(t *testing.T) {
		// Leftmost-first matching stops a|aa at "a" on its own. As a pattern
		// for the whole candidate it must still match "aa…".
		r := mustNew(t, `AKIA|AKIAIOSFODNN7EXAMPLE`)
		if got, n := r.Redact(awsKey); got != awsKey || n != 0 {
			t.Fatalf("%q, %d", got, n)
		}
	})
	t.Run("a class pattern", func(t *testing.T) {
		r := mustNew(t, `[0-9a-f]{32}`)
		if got, n := r.Redact(hex32 + " " + base64x32); got != hex32+" [redacted]" || n != 1 {
			t.Fatalf("%q, %d", got, n)
		}
	})
	t.Run("a prefixed key is matched with its prefix", func(t *testing.T) {
		rest := strings.TrimPrefix(githubKey, "gh"+"p_")
		if got, n := mustNew(t, rest).Redact(githubKey); got != "[redacted]" || n != 1 {
			t.Fatalf("matched without the prefix: %q, %d", got, n)
		}
		if got, n := mustNew(t, `ghp_[A-Za-z0-9]{36}`).Redact(githubKey); got != githubKey || n != 0 {
			t.Fatalf("not matched with the prefix: %q, %d", got, n)
		}
	})
	t.Run("an authorization value is matched without the scheme", func(t *testing.T) {
		in := "Authorization: Bearer " + bearer
		if got, n := mustNew(t, `Bearer .*`, `Authorization.*`).Redact(in); n != 1 || strings.Contains(got, bearer) {
			t.Fatalf("matched with the scheme: %q, %d", got, n)
		}
		if got, n := mustNew(t, `mF_9\.B5f-4\.1JqM`).Redact(in); got != in || n != 0 {
			t.Fatalf("not matched as the value: %q, %d", got, n)
		}
	})
	t.Run("flags in a pattern", func(t *testing.T) {
		if got, n := mustNew(t, `(?i)akiaiosfodnn7example`).Redact(awsKey); got != awsKey || n != 0 {
			t.Fatalf("%q, %d", got, n)
		}
	})
	t.Run("a grown span is matched as it is replaced", func(t *testing.T) {
		in := "GITHUB_TOKEN=" + githubKey
		if got, n := mustNew(t, `ghp_[A-Za-z0-9]{36}`).Redact(in); got != "[redacted]" || n != 1 {
			t.Fatalf("%q, %d", got, n)
		}
		if got, n := mustNew(t, `GITHUB_TOKEN=ghp_[A-Za-z0-9]{36}`).Redact(in); got != in || n != 0 {
			t.Fatalf("%q, %d", got, n)
		}
	})
	t.Run("a pattern for one of two candidates that overlap in part", func(t *testing.T) {
		// The run ends at the token's first dot and the token goes on: the
		// two form one span. A pattern for the token alone, or for the run
		// alone, does not match that span, and nothing is kept.
		in := "session_token_value_0001=" + jwt
		for _, p := range []string{`eyJ[A-Za-z0-9_.-]+`, `session_token_value_0001=eyJ[A-Za-z0-9_-]+`} {
			if got, n := mustNew(t, p).Redact(in); got != "[redacted]" || n != 1 {
				t.Errorf("pattern %q: %q, %d", p, got, n)
			}
		}
		if got, n := mustNew(t, `session_token_value_0001=eyJ[A-Za-z0-9_.-]+`).Redact(in); got != in || n != 0 {
			t.Fatalf("%q, %d", got, n)
		}
	})
	t.Run("an empty allowlist", func(t *testing.T) {
		for _, r := range []*redact.Redactor{mustNew(t), nil, {}} {
			if got, n := r.Redact(awsKey); got != "[redacted]" || n != 1 {
				t.Fatalf("%q, %d", got, n)
			}
		}
	})
}

// TestInvalidAllowlist checks that a bad pattern is refused, and that the
// refusal never holds the pattern.
func TestInvalidAllowlist(t *testing.T) {
	secretish := "SECRETPATTERN"
	cases := []struct {
		name    string
		pattern string
		want    string
	}{
		{"empty", "", "is empty"},
		{"unclosed group", secretish + "(", "missing closing )"},
		{"unopened group", secretish + ")", "unexpected )"},
		{"bad class", "[" + secretish, "missing closing ]"},
		{"bad repeat", secretish + "{2,1}", "invalid repeat count"},
		{"nested repeat over the limit", "(" + secretish + "{1000}){1000}", "invalid repeat count"},
		{"trailing backslash", secretish + `\`, "trailing backslash"},
		{"lookahead", "(?=" + secretish + ")", "invalid or unsupported Perl syntax"},
		{"a group that closes the wrapper", secretish + ")|(?:" + secretish, "unexpected )"},
		{"too long", strings.Repeat("a", redact.MaxPatternBytes+1), "is longer than 256 bytes"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, err := range []error{redact.CheckPattern(c.pattern), newError(c.pattern)} {
				if err == nil {
					t.Fatal("accepted")
				}
				if !strings.Contains(err.Error(), c.want) {
					t.Errorf("error %q does not say %q", err, c.want)
				}
				if strings.Contains(err.Error(), secretish) || strings.Contains(err.Error(), "aaaa") {
					t.Errorf("error quotes the pattern: %q", err)
				}
			}
		})
	}
	t.Run("the longest pattern is accepted", func(t *testing.T) {
		if err := redact.CheckPattern(strings.Repeat("a", redact.MaxPatternBytes)); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("the error names the entry", func(t *testing.T) {
		_, err := redact.New([]string{"ok", "(" + secretish})
		if err == nil || !strings.Contains(err.Error(), "pattern 2") || strings.Contains(err.Error(), secretish) {
			t.Fatalf("%v", err)
		}
	})
	t.Run("too many", func(t *testing.T) {
		many := make([]string, redact.MaxPatterns)
		for i := range many {
			many[i] = "a"
		}
		if _, err := redact.New(many); err != nil {
			t.Fatalf("%d patterns refused: %v", len(many), err)
		}
		if _, err := redact.New(append(many, "a")); err == nil || !strings.Contains(err.Error(), "more than 100") {
			t.Fatalf("%d patterns: %v", len(many)+1, err)
		}
	})
}

func newError(pattern string) error {
	_, err := redact.New([]string{pattern})
	return err
}

// TestNoValueInAnyResult checks that nothing the scanner returns holds a
// value it replaced.
func TestNoValueInAnyResult(t *testing.T) {
	secrets := []string{awsKey, awsTempKey, githubKey, githubPat, slackKey, slackApp, slackHook, googleKey, stripeKey,
		stripeRK, modelKey, jwt, hex32, base64x32, pemBlock}
	in := strings.Join(secrets, "\nand\n") + "\nAuthorization: Bearer " + bearer + "\nAuthorization: Basic " + basic
	got, n := mustNew(t).Redact(in)
	if n != len(secrets)+2 {
		t.Fatalf("replaced %d of %d", n, len(secrets)+2)
	}
	for _, s := range append(secrets, bearer, basic, pemBody[:40]) {
		if strings.Contains(got, s) {
			t.Errorf("the result holds a replaced value (%d bytes)", len(s))
		}
	}
	if strings.Count(got, redact.Placeholder) != n {
		t.Fatalf("placeholders %d, count %d", strings.Count(got, redact.Placeholder), n)
	}
}

// TestDeterministic checks that the same text gives the same result, from
// one redactor and from another, and that the input is not changed.
func TestDeterministic(t *testing.T) {
	in := "a " + awsKey + " b " + jwt + "\n" + pemBlock + " c " + hex32
	keep := strings.Clone(in)
	first, firstMarks := mustNew(t).RedactMarked(in)
	for i := 0; i < 20; i++ {
		got, marks := mustNew(t).RedactMarked(in)
		if got != first || fmt.Sprint(marks) != fmt.Sprint(firstMarks) {
			t.Fatalf("run %d differs", i)
		}
	}
	if in != keep {
		t.Fatal("the input changed")
	}
	// Redacting what was redacted finds nothing more.
	if again, n := mustNew(t).Redact(first); again != first || n != 0 {
		t.Fatalf("a second pass replaced %d", n)
	}
}

// TestInvalidUTF8 checks that bytes that are not text neither stop the scan
// nor get cut: every byte outside a replaced span is kept as it was.
func TestInvalidUTF8(t *testing.T) {
	r := mustNew(t)
	in := "\xff\xfe " + awsKey + " \xc3 é\xe6\x97 " + hex32 + "\xff"
	got, n := r.Redact(in)
	want := "\xff\xfe [redacted] \xc3 é\xe6\x97 [redacted]\xff"
	if got != want || n != 2 {
		t.Fatalf("%q, %d", got, n)
	}
	// Valid text stays valid.
	valid := "é" + awsKey + "日本" + hex32 + "é"
	if got, _ := r.Redact(valid); !utf8.ValidString(got) || got != "é[redacted]日本[redacted]é" {
		t.Fatalf("%q", got)
	}
}

// TestLongText checks that the work grows with the text and not faster: a
// megabyte of the worst inputs for each rule finishes in about a second, and
// is given far more than that here. An input whose work grew with the square
// of its size would take minutes.
func TestLongText(t *testing.T) {
	r := mustNew(t, `[a-f0-9]{1,200}x`, `(?:a|b|c|d|e|f|[0-9])*z`, strings.Repeat(`[a-f0-9]?`, 28))
	size := 1 << 20
	if raceEnabled {
		size = 1 << 17 // the detector slows the scan about tenfold
	}
	inputs := map[string]string{
		"one long run":           strings.Repeat("a1b2c3d4e5f6", size/12),
		"many short runs":        strings.Repeat(hex32+" ", size/33),
		"begin lines, no end":    strings.Repeat("-----BEGIN "+"PRIVATE KEY-----\n", size/28),
		"base64 lines":           strings.Repeat("QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo=\n", size/37),
		"token prefixes":         strings.Repeat("eyJ sk- ghp_ xoxb- AIza AKIA Authorization: Bearer ", size/52),
		"dots":                   "eyJ" + strings.Repeat("abcde.", size/6),
		"prose":                  strings.Repeat("The quick brown fox jumps over the lazy dog. ", size/45),
		"begin lines as headers": strings.Repeat("x:-----BEGIN "+"PRIVATE KEY-----\n", size/30),
		"end lines":              strings.Repeat("QUJDREVGR0hJ\n-----END "+"PRIVATE KEY-----\n", size/39),
		"one byte, then a value": strings.Repeat("=", size) + hex32,
		"authorization headers":  strings.Repeat("Authorization: Bearer \n", size/23),
	}
	for name, in := range inputs {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			got, n := r.Redact(in)
			if d := time.Since(start); d > 20*time.Second {
				t.Fatalf("took %v for %d bytes", d, len(in))
			}
			if n == 0 && got != in {
				t.Fatal("changed without a replacement")
			}
		})
	}
}

// FuzzRedact checks, for any text, that the scan does not panic, gives the
// same result twice, replaces exactly what it counts, keeps valid text
// valid, and leaves every byte outside its replacements where it was.
func FuzzRedact(f *testing.F) {
	for _, s := range []string{
		"", "plain", awsKey, githubKey, jwt, pemBlock, "Authorization: Bearer " + bearer,
		"x " + hex32 + "\n<source>" + base64x32 + "</source>", "\xff" + awsKey + "\xfe", "[redacted]",
		"-----BEGIN " + "PRIVATE KEY-----\n" + pemBody[:70], pemBody + "-----END " + "PRIVATE KEY-----",
		"KEY=" + githubKey + "." + hex32, strings.Repeat("a1", 40),
	} {
		f.Add(s)
	}
	r, err := redact.New([]string{`[0-9a-f]{32}`, `AKIAIOSFODNN7EXAMPLE`})
	if err != nil {
		f.Fatal(err)
	}
	plain, err := redact.New(nil)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(strings.Repeat("=", 40) + hex32)
	f.Add("key=" + strings.Repeat("0", 64) + hex32 + "_x" + awsKey)
	f.Add(githubKey[:14])
	f.Add("x:-----BEGIN " + "PRIVATE KEY-----\n> " + pemBody[:70])
	f.Add("-----BEGIN " + "PRIVATE KEY----- " + strings.Repeat("A", 64) + " abcd")
	f.Fuzz(func(t *testing.T, in string) {
		keep := strings.Clone(in)
		for _, red := range []*redact.Redactor{plain, r, nil} {
			passage := red == nil // the third pass scans as a passage
			if passage {
				red = plain
			}
			out, marks := red.RedactMarked(in)
			again, n := red.Redact(in)
			if again != out || n != len(marks) {
				t.Fatalf("two scans differ")
			}
			if passage {
				// A passage is scanned for everything a heading is, and more.
				whole, wholeMarks := out, marks
				out, marks = red.RedactPassage(in)
				if len(wholeMarks) > 0 && len(marks) == 0 {
					t.Fatalf("the passage scan replaced nothing where the plain scan replaced %d in %q", len(wholeMarks), whole)
				}
				if rest, _ := red.RedactMarked(out); rest != out {
					t.Fatal("the plain scan finds more in what the passage scan left")
				}
			}
			if in != keep {
				t.Fatal("the input changed")
			}
			if len(marks) == 0 && out != in {
				t.Fatal("changed without a replacement")
			}
			if utf8.ValidString(in) && !utf8.ValidString(out) {
				t.Fatal("valid text became invalid")
			}
			// Taking the placeholders out at their marks leaves pieces of the
			// input, in order, from its first byte to its last: nothing else
			// was added or moved.
			pos, last := 0, 0
			for i, m := range marks {
				if m < last || m+len(redact.Placeholder) > len(out) || out[m:m+len(redact.Placeholder)] != redact.Placeholder {
					t.Fatalf("mark %d of %d is not at a placeholder", i, len(marks))
				}
				piece := out[last:m]
				if i == 0 {
					if !strings.HasPrefix(in, piece) {
						t.Fatal("the start of the text is not from the input")
					}
					pos = len(piece)
				} else {
					at := strings.Index(in[pos:], piece)
					if at < 0 {
						t.Fatal("text between replacements is not from the input")
					}
					pos += at + len(piece)
				}
				last = m + len(redact.Placeholder)
			}
			if len(marks) > 0 {
				if !strings.HasSuffix(in[pos:], out[last:]) {
					t.Fatal("the end of the text is not from the input")
				}
				// Every replacement took out at least the shortest candidate.
				if removed := len(in) - (len(out) - len(marks)*len(redact.Placeholder)); removed < 8*len(marks) {
					t.Fatalf("%d replacements removed %d bytes", len(marks), removed)
				}
			}
			// The plain redactor finds nothing more in its own output.
			if red == plain && !passage {
				if _, n := plain.Redact(out); n != 0 {
					t.Fatalf("a second pass replaced %d", n)
				}
			}
		}
	})
}

// The cases below were found by review: each is a value, or a part of one,
// that an earlier form of a rule left in the text.

// TestTokenJoinedToAName checks that a prefixed token is found after an
// underscore or a dash, where a word boundary is not one, and that the end
// of it is not left behind.
func TestTokenJoinedToAName(t *testing.T) {
	r := mustNew(t)
	short := "sk" + "-abcdefghij0123456789"
	slack := "xox" + "b-1234567890-abcdefgh"
	cases := map[string]string{
		"id_" + awsKey:     "id_[redacted]",
		awsKey + "_x":      "[redacted]_x",
		"key_" + short:     "key_[redacted]",
		"tok_" + slack:     "tok_[redacted]",
		"x-" + awsKey:      "x-[redacted]",
		"(" + awsKey + ")": "([redacted])",
		"x_" + jwt + " e":  "[redacted] e", // the run that holds the name is the span
		awsKey + "MORE7 e": "[redacted] e",
		"a risk-management-and-compliance-review x": "a risk-management-and-compliance-review x",
	}
	for in, want := range cases {
		if got, _ := r.Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestAuthorizationForms checks the forms a header reaches a note in, and
// that the value is taken to its end whatever it holds.
func TestAuthorizationForms(t *testing.T) {
	r := mustNew(t)
	cases := map[string]string{
		"Authorization: Bearer abcdefgh!secretrest":            "Authorization: Bearer [redacted]",
		"Authorization: Bearer abcdefghijkl<MORE_SECRET":       "Authorization: Bearer [redacted]",
		"Authorization: Bearer abcdefghijkl>MORE_SECRET":       "Authorization: Bearer [redacted]",
		`Authorization: Bearer abcdefgh\ijkl_SECRET`:           `Authorization: Bearer [redacted]`,
		"Authorization: Bearer abc:defghijklmnop next":         "Authorization: Bearer [redacted] next",
		`-H 'Authorization: Bearer "abcdefghijkl"'`:            `-H 'Authorization: Bearer "[redacted]"'`,
		`{\"Authorization\": \"Bearer abcdefghijkl\"}`:         `{\"Authorization\": \"Bearer [redacted]\"}`,
		"Authorization:\n  Bearer abcdefghijkl\nnext":          "Authorization:\n  Bearer [redacted]\nnext",
		"authorization=bearer%20abcdefghijkl&x=1":              "authorization=bearer%20[redacted]",
		"AUTHORIZATION:Basic   " + basic:                       "AUTHORIZATION:Basic   [redacted]",
		"X_Authorization: Bearer abcdefghijkl":                 "X_Authorization: Bearer [redacted]",
		"Authorization: Bearer <your-token-here>":              "Authorization: Bearer <your-token-here>",
		"Authorization: Bearer ${API_TOKEN_VALUE}":             "Authorization: Bearer ${API_TOKEN_VALUE}",
		"Authorization: Bearer {{token_value}}":                "Authorization: Bearer {{token_value}}",
		"Authorization: Basic abc1234":                         "Authorization: Basic abc1234",
		"The Authorization header takes a Bearer token value.": "The Authorization header takes a Bearer token value.",
	}
	for in, want := range cases {
		if got, _ := r.Redact(in); got != want {
			t.Errorf("Redact(%q)\n   = %q\nwant %q", in, got, want)
		}
	}
}

// TestAuthorizationMinimumLength checks that a value below the eight-byte
// minimum is left alone, and that a candidate at the boundary is replaced
// whole instead of being trimmed below the minimum.
func TestAuthorizationMinimumLength(t *testing.T) {
	r := mustNew(t)
	for _, in := range []string{
		"Authorization: Bearer abc1234",
		"Authorization: Basic abc1234",
	} {
		if got, n := r.Redact(in); got != in || n != 0 {
			t.Errorf("Redact(%q) = %q, %d; want it unchanged", in, got, n)
		}
	}
	for _, in := range []string{
		"Authorization: Bearer ........",
		"Authorization: Bearer abcdefg.",
	} {
		got, n := r.Redact(in)
		if got != "Authorization: Bearer [redacted]" || n != 1 {
			t.Errorf("Redact(%q) = %q, %d; want the whole value replaced", in, got, n)
		}
	}
}

// TestOneLinePrivateKeyShortLastPiece checks that a one-line key whose
// last piece is shorter than the long pieces still replaces that piece.
func TestOneLinePrivateKeyShortLastPiece(t *testing.T) {
	r := mustNew(t)
	begin := "-----BEGIN " + "PRIVATE KEY-----"
	body := strings.ReplaceAll(strings.TrimSuffix(pemBody, "\n"), "\n", " ")
	for _, tc := range []struct{ in, want string }{
		{begin + " " + body + " abcd", "[redacted]"},
		{`KEY="` + begin + " " + body + ` abcd"}`, `KEY="[redacted]"}`},
		{begin + " " + strings.Repeat("A", 64) + " abcd", "[redacted]"},
	} {
		got, n := r.Redact(tc.in)
		if got != tc.want || n != 1 {
			t.Errorf("Redact(%q) = %q, %d; want %q, 1", tc.in, got, n, tc.want)
		}
	}
}

// TestPaddedValue checks that bytes of little entropy joined to a value do
// not hide it: the run is a candidate when any 32 bytes in a row are.
func TestPaddedValue(t *testing.T) {
	r := mustNew(t)
	for _, in := range []string{
		"key=" + strings.Repeat("0", 64) + hex32,
		strings.Repeat("-", 70) + hex32,
		"TOKEN" + strings.Repeat("=", 60) + hex32,
		hex32 + strings.Repeat("A", 200),
		strings.Repeat("a", 100) + hex32 + strings.Repeat("a", 100),
		strings.Repeat("=", 33) + hex32[:31] + strings.Repeat("=", 33) + hex32,
	} {
		if got, n := r.Redact("x " + in + " y"); got != "x [redacted] y" || n != 1 {
			t.Errorf("a padded value was left: %q, %d", got, n)
		}
	}
	// Padding alone, and a value too short with any padding, stay.
	for _, in := range []string{
		strings.Repeat("=", 400),
		strings.Repeat("a1", 200),
		strings.Repeat("0", 64) + hex32[:8] + strings.Repeat("0", 64),
		"a" + strings.Repeat("=", 31) + "1" + strings.Repeat("=", 31) + "b",
	} {
		if got, n := r.Redact("x " + in + " y"); n != 0 {
			t.Errorf("padding was replaced: %q", got)
		}
	}
}

// TestEncryptedTokenWithAnEmptySegment checks a directly encrypted token,
// whose second segment is empty: it is one value.
func TestEncryptedTokenWithAnEmptySegment(t *testing.T) {
	jwe := "eyJ" + "hbGciOiJkaXIiLCJlbmMiOiJBMTI4R0NNIn0" + "..48V1_ALb6US04U3b." + "5eym8TW_c8SuK0ltJ3rpYIzOeDQz7TALvtu6UG9oMo4vpzs9tX_EFShS8iB7j6ji" + ".XFBoMYUZodetZdvTiFvSkQ"
	if got, n := mustNew(t).Redact("t " + jwe + ". Next"); got != "t [redacted]. Next" || n != 1 {
		t.Fatalf("%q, %d", got, n)
	}
}

// TestPrivateKeyLayouts checks the layouts a cut key was found to leak its
// short last line in.
func TestPrivateKeyLayouts(t *testing.T) {
	r := mustNew(t)
	lines := append(strings.Split(strings.TrimSuffix(pemBody, "\n"), "\n")[:3], "q1w2e3SHORTLASTLINE==")
	last := lines[len(lines)-1]
	if len(last) >= 32 {
		t.Fatal("the last line of the test key is not short")
	}
	begin, end := "-----BEGIN "+"PRIVATE KEY-----", "-----END "+"PRIVATE KEY-----"
	cases := map[string]string{
		"escaped line breaks, no begin line": strings.Join(lines[2:], `\n`) + `\n` + end + `\n", "id": 1`,
		"space at the end of lines, no end":  begin + "\n" + strings.Join(lines, "  \n") + "  \n",
		"tab at the end of lines, no begin":  strings.Join(lines[1:], "\t\n") + "\t\n" + end,
		"a quote mark, no end":               "> " + begin + "\n> " + strings.Join(lines, "\n> "),
		"a quote mark, no begin":             "> " + strings.Join(lines[2:], "\n> ") + "\n> " + end,
		"on one line, no end":                `KEY="` + begin + " " + strings.Join(lines, " "),
		"windows line breaks, no begin":      strings.Join(lines[2:], "\r\n") + "\r\n" + end,
	}
	for name, in := range cases {
		got, n := r.Redact(in)
		if n == 0 || strings.Contains(got, last) || strings.Contains(got, lines[2][:20]) {
			t.Errorf("%s: the key is in the result: %q", name, got)
		}
	}
}

// TestWrappedPattern checks that a pattern is wrapped as it was parsed: one
// that is valid on its own is accepted and matches the whole candidate.
func TestWrappedPattern(t *testing.T) {
	if got, n := mustNew(t, `\QAKIAIOSFODNN7EXAMPLE`).Redact(awsKey + " " + awsTempKey); got != awsKey+" [redacted]" || n != 1 {
		t.Fatalf("%q, %d", got, n)
	}
	if got, n := mustNew(t, `\QAKIA`).Redact(awsKey); n != 1 {
		t.Fatalf("a partial literal kept the key: %q", got)
	}
}

// TestPassageEdges checks the rule for the text of a passage: the piece of
// a value that the start or the end of the passage cut off is replaced, and
// a text that ends where its words end is left alone.
func TestPassageEdges(t *testing.T) {
	r := mustNew(t)
	cut := []struct{ in, want string }{
		{"word word " + githubKey[:10], "word word [redacted]"},
		{"word word " + githubKey[:24], "word word [redacted]"},
		{"aws_access_key_id = " + awsKey[:19], "aws_access_key_id = [redacted]"},
		{awsKey[4:] + " rest of the passage", "[redacted] rest of the passage"},
		{jwt[len(jwt)-36:] + " and more", "[redacted] and more"},
		{"token " + jwt[:30], "token [redacted]"},
		{pemBody[70:95] + "\nmore", "[redacted]\nmore"},
		{hex32[:20], "[redacted]"},
		{githubKey[20:] + "\nmiddle\n" + awsKey[:14], "[redacted]\nmiddle\n[redacted]"},
	}
	for _, c := range cut {
		got, marks := r.RedactPassage(c.in)
		if got != c.want || len(marks) != strings.Count(c.want, "[redacted]") {
			t.Errorf("RedactPassage(%q) = %q, %v; want %q", c.in, got, marks, c.want)
		}
		// A heading is not cut, and is scanned without the rule.
		if plain, _ := r.RedactMarked(c.in); plain == c.want && len(c.in) < 32 {
			t.Errorf("the plain scan replaced the piece in %q", c.in)
		}
	}
	for _, in := range []string{
		"A passage that ends where its sentence ends.",
		"A passage that ends with a line break\n",
		"Ends with a short word v2",
		"Ends with a number 2026-12-16",
		"Ends with a word wordsonly",
		"  starts and ends with space  ",
		"Ends with a full stop after sha256sum.",
		".hidden1234 starts with a dot",
		"v2 starts short and ends short x1",
		"",
	} {
		if got, marks := r.RedactPassage(in); got != in || len(marks) != 0 {
			t.Errorf("RedactPassage(%q) = %q", in, got)
		}
	}
	// Whole values are replaced as in any text, once.
	if got, marks := r.RedactPassage(awsKey); got != "[redacted]" || len(marks) != 1 {
		t.Fatalf("%q %v", got, marks)
	}
	// The allowlist is asked about a piece like any candidate.
	if got, _ := mustNew(t, `config\.v2\.json`).RedactPassage("see config.v2.json"); got != "see config.v2.json" {
		t.Fatalf("%q", got)
	}
	if got, _ := r.RedactPassage("see config.v2.json"); got != "see [redacted]" {
		t.Fatalf("%q", got)
	}
}
