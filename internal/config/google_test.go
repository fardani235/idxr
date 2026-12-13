package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testClientID = "1234-abc.apps.googleusercontent.com"

func TestGoogleSettingsAreChecked(t *testing.T) {
	for _, tc := range []struct {
		name string
		g    Google
		want string // "" means accepted
	}{
		{"not set", Google{}, ""},
		{"only white space", Google{ClientID: "  ", Account: "\t"}, ""},
		{"both", Google{ClientID: testClientID, Account: "a@example.com"}, ""},
		{"trimmed", Google{ClientID: " " + testClientID + " ", Account: " a@example.com\n"}, ""},
		{"no suffix", Google{ClientID: "my-client", Account: "a@example.com"}, "google.client_id"},
		{"a suffix that goes on", Google{ClientID: testClientID + ".evil.example", Account: "a@example.com"}, "google.client_id"},
		{"only the suffix", Google{ClientID: ".apps.googleusercontent.com", Account: "a@example.com"}, "google.client_id"},
		{"a URL", Google{ClientID: "https://x/" + testClientID, Account: "a@example.com"}, "google.client_id"},
		{"a control character", Google{ClientID: "a\x1b[2J" + testClientID, Account: "a@example.com"}, "google.client_id"},
		{"a line break", Google{ClientID: "a\nb" + testClientID, Account: "a@example.com"}, "google.client_id"},
		{"too long", Google{ClientID: strings.Repeat("a", 300) + ".apps.googleusercontent.com", Account: "a@example.com"}, "google.client_id"},
		{"a display name", Google{ClientID: testClientID, Account: "Person <a@example.com>"}, "google.account"},
		{"two addresses", Google{ClientID: testClientID, Account: "a@example.com,b@example.com"}, "google.account"},
		{"not an address", Google{ClientID: testClientID, Account: "person"}, "google.account"},
		{"a client ID alone", Google{ClientID: testClientID}, "google.account is not set"},
		{"an account alone", Google{Account: "a@example.com"}, "google.client_id is not set"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			cfg.Google = tc.g
			err := cfg.Normalize()
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("rejected: %v", err)
			case tc.want != "" && (err == nil || !strings.HasPrefix(err.Error(), tc.want)):
				t.Fatalf("err = %v, want one that starts with %q", err, tc.want)
			}
			if err != nil && strings.ContainsAny(err.Error(), "\x1b\n") {
				t.Fatalf("the message carries a control character: %q", err)
			}
			if tc.want == "" && (cfg.Google.ClientID != strings.TrimSpace(tc.g.ClientID) || cfg.Google.Set() != (strings.TrimSpace(tc.g.ClientID) != "")) {
				t.Fatalf("%+v", cfg.Google)
			}
		})
	}
}

func TestGoogleSettingsAreSavedAndRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "idxr", "config.json")
	// A file with no google section is not set.
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"version": 2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, exists, err := Load(path)
	if err != nil || !exists || cfg.Google.Set() || cfg.Google != (Google{}) {
		t.Fatalf("%+v %v %v", cfg.Google, exists, err)
	}
	cfg.Google = Google{ClientID: testClientID, Account: "a@example.com"}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o", info.Mode().Perm())
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `"client_id": "`+testClientID+`"`) || !strings.Contains(string(data), `"account": "a@example.com"`) {
		t.Fatalf("%s", data)
	}
	// The section holds the two public values and nothing else.
	raw, err := readRaw(path)
	if err != nil {
		t.Fatal(err)
	}
	if section, ok := raw["google"].(map[string]any); !ok || len(section) != 2 {
		t.Fatalf("the google section is %v", raw["google"])
	}
	again, _, err := Load(path)
	if err != nil || again.Google != cfg.Google {
		t.Fatalf("%+v %v", again.Google, err)
	}
	// A file with one of the pair is rejected, and the problem names the
	// missing value.
	if err := os.WriteFile(path, []byte(`{"version": 2, "google": {"client_id": "`+testClientID+`"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(path); err == nil || !strings.Contains(err.Error(), "google.account is not set") {
		t.Fatalf("err = %v", err)
	}
}

func TestGoogleSettingsFromTheEnvironmentAndFlags(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cfg, err := Apply(Default(), env(map[string]string{"IDXR_GOOGLE_CLIENT_ID": testClientID, "IDXR_GOOGLE_ACCOUNT": "a@example.com"}), Overrides{})
	if err != nil || cfg.Google != (Google{ClientID: testClientID, Account: "a@example.com"}) {
		t.Fatalf("%+v %v", cfg.Google, err)
	}
	other := "b@example.com"
	cfg, err = Apply(Default(), env(map[string]string{"IDXR_GOOGLE_CLIENT_ID": testClientID, "IDXR_GOOGLE_ACCOUNT": "a@example.com"}),
		Overrides{GoogleAccount: &other})
	if err != nil || cfg.Google.Account != other {
		t.Fatalf("%+v %v", cfg.Google, err)
	}
	// A bad value names where it came from.
	bad := "Person <a@example.com>"
	if _, err := Apply(Default(), env(map[string]string{"IDXR_GOOGLE_CLIENT_ID": testClientID}), Overrides{GoogleAccount: &bad}); err == nil ||
		!strings.Contains(err.Error(), "google.account") || !strings.Contains(err.Error(), "--google-account") {
		t.Fatalf("err = %v", err)
	}
	if _, err := Apply(Default(), env(map[string]string{"IDXR_GOOGLE_CLIENT_ID": "nope", "IDXR_GOOGLE_ACCOUNT": "a@example.com"}), Overrides{}); err == nil ||
		!strings.Contains(err.Error(), "google.client_id") || !strings.Contains(err.Error(), "IDXR_GOOGLE_CLIENT_ID") {
		t.Fatalf("err = %v", err)
	}
	// One of the pair from the environment is rejected as in the file.
	if _, err := Apply(Default(), env(map[string]string{"IDXR_GOOGLE_CLIENT_ID": testClientID}), Overrides{}); err == nil ||
		!strings.Contains(err.Error(), "google.account is not set") {
		t.Fatalf("err = %v", err)
	}
}

func TestGoogleKeyringAccounts(t *testing.T) {
	if got := GoogleSecretAccount("Person@Example.COM"); got != "google-client-secret:person@example.com" {
		t.Errorf("%q", got)
	}
	if got := GoogleTokenAccount("Person@Example.COM"); got != "google-refresh-token:person@example.com" {
		t.Errorf("%q", got)
	}
}
