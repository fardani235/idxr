package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCheckAddress(t *testing.T) {
	for _, ok := range []string{"a@example.com", "First.Last+tag@mail.example.co.uk", "x_y-z%1@a-b.io"} {
		if err := CheckAddress(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for in, want := range map[string]string{
		"Person <a@example.com>":                  "without a display name",
		"<a@example.com>":                         "without a display name",
		"a@example.com, b@example.com":            "not one bare address",
		"a@example":                               "not one bare address",
		"a/b@example.com":                         "not one bare address",
		"../x@example.com":                        "not one bare address",
		".a@example.com":                          "not one bare address",
		"a..b@example.com":                        "not one bare address",
		"a@example.com\n":                         "control character",
		"a b@example.com":                         "not one bare address",
		strings.Repeat("a", 250) + "@example.com": "longer than",
	} {
		err := CheckAddress(in)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", in, err, want)
		}
	}
}

func TestMailSettingsAreNormalized(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	c := Default()
	c.Mail = Mail{Address: " a@example.com ", Folder: "~/mail/../mail"}
	if err := c.Normalize(); err != nil {
		t.Fatal(err)
	}
	if c.Mail.Address != "a@example.com" || c.Mail.Folder != filepath.Join(home, "mail") {
		t.Fatalf("%+v", c.Mail)
	}
	c.Mail = Mail{Folder: "relative/mail"}
	if err := c.Normalize(); err == nil || !strings.Contains(err.Error(), "mail.folder") || !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("relative: %v", err)
	}
	c.Mail = Mail{Address: "Person <a@example.com>"}
	if err := c.Normalize(); err == nil || !strings.HasPrefix(err.Error(), "mail.address") {
		t.Fatalf("display name: %v", err)
	}
	// The error names the variable or the flag that gave the value.
	_, err = Apply(Default(), env(map[string]string{"IDXR_MAIL_ADDRESS": "Person <a@example.com>"}), Overrides{})
	if err == nil || !strings.Contains(err.Error(), "(set by IDXR_MAIL_ADDRESS)") {
		t.Fatalf("%v", err)
	}
	_, err = Apply(Default(), nil, Overrides{MailFolder: str("rel")})
	if err == nil || !strings.Contains(err.Error(), "(set by --mail-folder)") {
		t.Fatalf("%v", err)
	}
}

func TestTheDefaultMailFolder(t *testing.T) {
	got, err := DefaultMailFolder("Me@Example.com", "/data")
	if err != nil || got != filepath.Join("/data", "idxr", "mail", "me@example.com") {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := DefaultMailFolder("a/../../b@example.com", "/data"); err == nil {
		t.Fatal("an address with separators made a folder")
	}
	c := Default()
	if _, _, err := c.MailFolder("/data"); err == nil {
		t.Fatal("a folder without an address")
	}
	c.Mail.Address = "a@example.com"
	if f, def, err := c.MailFolder("/data"); err != nil || !def || f != filepath.Join("/data", "idxr", "mail", "a@example.com") {
		t.Fatalf("%q %v %v", f, def, err)
	}
	c.Mail.Folder = "/elsewhere"
	if f, def, err := c.MailFolder("/data"); err != nil || def || f != "/elsewhere" {
		t.Fatalf("%q %v %v", f, def, err)
	}
}

func TestDataDir(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the XDG rule is the Linux one")
	}
	t.Setenv("XDG_DATA_HOME", "/xdg/data")
	if d, err := DataDir(); err != nil || d != "/xdg/data" {
		t.Fatalf("%q %v", d, err)
	}
	t.Setenv("XDG_DATA_HOME", "relative")
	home, _ := os.UserHomeDir()
	if d, err := DataDir(); err != nil || d != filepath.Join(home, ".local", "share") {
		t.Fatalf("%q %v", d, err)
	}
}

func TestTheMailSettingsAreSavedAndRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c := Default()
	c.Folder = "/notes"
	c.Mail = Mail{Address: "a@example.com", Folder: "/tmp/mail"}
	if err := Save(path, c); err != nil {
		t.Fatal(err)
	}
	got, _, err := Load(path)
	if err != nil || got.Mail != c.Mail {
		t.Fatalf("%+v %v", got.Mail, err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `"mail": {`) || strings.Contains(strings.ToLower(string(data)), "password") {
		t.Fatalf("%s", data)
	}
}
