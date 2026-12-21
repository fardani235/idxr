package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"idxr/internal/config"
)

// remoteOverrideConfig has one workspace whose own settings embed with the
// API endpoint, over global settings that send nothing.
func remoteOverrideConfig() config.Config {
	cfg := config.Default()
	cfg.Remote.URL = "https://api.example.com/v1"
	cfg.Workspaces = []config.Workspace{{Name: "work", Folder: "/work", Search: &config.SearchOverride{
		Mode: config.SearchHybrid, EmbeddingBackend: config.EmbedRemote, RemoteEmbeddingModel: "embed-x"}}}
	cfg.Active, cfg.Folder = "work", "/work"
	return cfg
}

// The button that confirms what leaves the machine is never on screen
// without the whole warning about what the active workspace's own settings
// send, at any size, with or without an error under the button. On a screen
// with no room for both, the warning is shown, the screen says so, and
// enter does not confirm.
func TestSetupOverrideWarningStaysWithTheButton(t *testing.T) {
	const warning = "With them the text of every indexed file in this folder leaves this machine: it is sent to " +
		"api.example.com to compute embeddings. Saving confirms that for this folder."
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	confirmed, refused := 0, 0
	for _, errText := range []string{"", strings.Repeat("the key could not be stored and this is a long reason. ", 6)} {
		for _, w := range []int{40, 60, 80, 120} {
			for h := 4; h <= 40; h++ {
				s := newSetup(remoteOverrideConfig(), false, "")
				s.det.Done = true
				s.check = func(string) error { return nil }
				s.folder.SetValue("/")
				s.row, s.errText = rowConfirm, errText
				if p := s.problems(); len(p) != 0 {
					t.Fatalf("the fixture has problems: %v", p)
				}
				screen := plain(s.view(w, h, newTheme(false)))
				line := oneLine(screen)
				where := fmt.Sprintf("%dx%d, error %t", w, h, errText != "")
				button, whole := strings.Contains(line, "[ Save ]"), strings.Contains(line, warning)
				if button && !whole {
					t.Fatalf("%s: the button is on screen without the whole warning:\n%s", where, screen)
				}
				if n := len(strings.Split(screen, "\n")); n > max(h, 5) {
					t.Fatalf("%s: the screen has %d rows", where, n)
				}
				checkWidth(t, screen, w)
				ok, _ := s.update(enter)
				switch {
				case button && whole:
					if s.warnHidden || !ok {
						t.Fatalf("%s: the warning and the button are shown, and enter did not confirm", where)
					}
					confirmed++
				default:
					if !s.warnHidden || ok {
						t.Fatalf("%s: enter confirmed a warning that was not on screen in full:\n%s", where, screen)
					}
					if !strings.Contains(line, "Make the terminal taller to confirm") && w >= 60 {
						t.Fatalf("%s: the screen does not say why it does not confirm:\n%s", where, screen)
					}
					refused++
				}
				if h >= 24 && w >= 80 && !(button && whole) {
					t.Fatalf("%s: an ordinary terminal cannot confirm:\n%s", where, screen)
				}
				if h >= 24 && w >= 80 && !strings.Contains(line, "The workspace work has search or OCR settings of its own") {
					t.Fatalf("%s: the notice is cut:\n%s", where, screen)
				}
			}
		}
	}
	if confirmed == 0 || refused == 0 {
		t.Fatalf("%d sizes confirmed, %d refused: the test did not see both", confirmed, refused)
	}

	// Without a warning the button confirms at any size, as before.
	cfg := remoteOverrideConfig()
	cfg.Workspaces[0].Search = &config.SearchOverride{Tokenizer: "unicode"}
	for h := 4; h <= 30; h++ {
		s := newSetup(cfg, false, "")
		s.det.Done = true
		s.check = func(string) error { return nil }
		s.folder.SetValue("/")
		s.row = rowConfirm
		s.view(60, h, newTheme(false))
		if ok, _ := s.update(enter); !ok || s.warnHidden {
			t.Fatalf("60x%d: a screen without a warning did not confirm", h)
		}
	}
}

// Below the minimum terminal size the setup screen is not drawn, so enter
// must not confirm the workspace's own settings unseen.
func TestSetupBelowMinimumSizeDoesNotConfirm(t *testing.T) {
	for _, size := range [][2]int{{40, 9}, {20, 5}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			w, srv, work := remoteOverrideWorld(t, "work")
			h := w.start(100, 70)
			h.until("setup", func() bool { return h.app.screen == scrSetup && h.app.setup.det.Done })
			for h.app.setup.row != rowConfirm {
				h.keys("down")
			}
			h.until("machine detection", func() bool { return h.app.setup.det.Done })
			before := w.configText()
			h.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			if !strings.Contains(h.screen(), "at least 40 by 10") {
				t.Fatalf("the minimum size message is not shown:\n%s", h.screen())
			}
			h.keys("enter")
			h.settle()
			if h.app.screen != scrSetup || h.app.setup.saving || h.app.store != nil || h.app.sess != nil || h.app.egressConfirmed {
				t.Fatalf("enter confirmed below the minimum size: screen %v, saving %v", h.app.screen, h.app.setup.saving)
			}
			if n := len(srv.Requests()); n != 0 {
				t.Fatalf("%d requests reached the endpoint", n)
			}
			if w.configText() != before {
				t.Fatal("the configuration file changed")
			}
			// At a size that can show the warning, enter confirms as usual.
			h.send(tea.WindowSizeMsg{Width: 100, Height: 70})
			h.confirmSetup()
			h.until("the work folder", func() bool { return h.app.screen == scrChat && h.app.rootPath == work })
		})
	}
}

// A file that cannot be read while the setup screen is open is not written
// over.
func TestSetupUnreadableFileEditIsNotOverwritten(t *testing.T) {
	w := newWorld(t)
	w.configure(nil)
	h := w.start(100, 70)
	h.untilChat()
	h.keys("ctrl+s")
	h.until("machine detection", func() bool { return h.app.screen == scrSetup && h.app.setup.det.Done })
	raw := w.rawConfig()
	rawWorkspace(raw, "default")["search"] = map[string]any{"tokenizer": "klingon"}
	data, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(w.cfgPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := config.Load(w.cfgPath); err == nil {
		t.Fatal("the fixture file is valid")
	}
	before := w.configText()
	h.confirmSetup()
	h.until("the refusal", func() bool { return !h.app.setup.saving && h.app.setup.errText != "" })
	if h.app.screen != scrSetup || !strings.Contains(h.app.setup.errText, "Nothing was saved") {
		t.Fatalf("the save was not refused: %q", h.app.setup.errText)
	}
	if after := w.configText(); after != before {
		t.Fatalf("a refused save changed the file:\n%s\n%s", before, after)
	}
}

// A workspace added to the file while the setup screen is open is not lost
// by a stale save, and the screen adopts the file's list.
func TestSetupAddedWorkspaceInTheFileIsKept(t *testing.T) {
	w := newWorld(t)
	w.configure(nil)
	h := w.start(100, 70)
	h.untilChat()
	h.keys("ctrl+s")
	h.until("machine detection", func() bool { return h.app.screen == scrSetup && h.app.setup.det.Done })
	edited := w.saved()
	edited.Workspaces = append(edited.Workspaces, config.Workspace{Name: "extra", Folder: filepath.Join(w.home, "extra")})
	if err := config.Save(w.cfgPath, edited); err != nil {
		t.Fatal(err)
	}
	before := w.configText()
	h.confirmSetup()
	h.until("the refusal", func() bool { return !h.app.setup.saving && h.app.setup.errText != "" })
	if h.app.screen != scrSetup || !strings.Contains(h.app.setup.errText, "Nothing was saved") {
		t.Fatalf("the save was not refused: %q", h.app.setup.errText)
	}
	if after := w.configText(); after != before {
		t.Fatalf("a refused save changed the file:\n%s\n%s", before, after)
	}
	h.confirmSetup()
	h.untilChat()
	if got := w.saved(); got.FindWorkspace("extra") < 0 {
		t.Fatalf("the added workspace was lost: %+v", got.Workspaces)
	}
}

// workspacesDiffer detects added, removed, and renamed workspaces.
func TestWorkspacesDifferDetectsListChanges(t *testing.T) {
	base := config.Default()
	base.Workspaces = []config.Workspace{{Name: "default", Folder: "/a"}, {Name: "work", Folder: "/b"}}
	base.Active = "default"
	same := base
	if workspacesDiffer(base, same) {
		t.Fatal("identical lists differ")
	}
	added := base
	added.Workspaces = append(append([]config.Workspace(nil), base.Workspaces...), config.Workspace{Name: "extra", Folder: "/c"})
	if !workspacesDiffer(base, added) {
		t.Fatal("an added workspace was not detected")
	}
	removed := base
	removed.Workspaces = base.Workspaces[:1]
	if !workspacesDiffer(base, removed) {
		t.Fatal("a removed workspace was not detected")
	}
	renamed := base
	renamed.Workspaces = []config.Workspace{{Name: "default", Folder: "/a"}, {Name: "job", Folder: "/b"}}
	if !workspacesDiffer(base, renamed) {
		t.Fatal("a renamed workspace was not detected")
	}
	active := base
	active.Active = "work"
	if !workspacesDiffer(base, active) {
		t.Fatal("a changed active workspace was not detected")
	}
}

// A workspace's own settings that were edited in the file while the setup
// screen was open are neither written over nor confirmed unseen: the save
// is refused once, the screen shows them, and the next save keeps them.
func TestSetupOverrideChangedInTheFileIsNotOverwritten(t *testing.T) {
	w := newWorld(t)
	w.configure(nil)
	h := w.start(100, 70)
	h.untilChat()
	h.keys("ctrl+s")
	h.until("machine detection", func() bool { return h.app.screen == scrSetup && h.app.setup.det.Done })
	if strings.Contains(oneLine(h.screen()), "settings of its own") {
		t.Fatalf("a notice without overrides:\n%s", h.screen())
	}

	// The file is edited by hand, as the overrides are.
	edited := w.saved()
	override := &config.SearchOverride{Tokenizer: "unicode", MinCosine: new(float64)}
	edited.Workspaces[0].Search, edited.Workspaces[0].OCR = override, &config.OCROverride{Language: "ind+eng"}
	if err := config.Save(w.cfgPath, edited); err != nil {
		t.Fatal(err)
	}
	before := w.configText()

	h.confirmSetup()
	h.until("the refusal", func() bool { return !h.app.setup.saving && h.app.setup.errText != "" })
	if h.app.screen != scrSetup || !strings.Contains(h.app.setup.errText, "Nothing was saved") {
		t.Fatalf("the save was not refused: %q", h.app.setup.errText)
	}
	if after := w.configText(); after != before {
		t.Fatalf("a refused save changed the file:\n%s\n%s", before, after)
	}
	// The screen now shows what the file holds.
	line := oneLine(h.screen())
	if !strings.Contains(line, "The workspace default has search or OCR settings of its own") ||
		!strings.Contains(line, "tokenizer unicode") || !strings.Contains(line, "OCR language ind+eng") {
		t.Fatalf("the screen does not show the file's settings:\n%s", h.screen())
	}

	// Saved again, they are kept.
	h.confirmSetup()
	h.untilChat()
	saved := w.saved()
	if !reflect.DeepEqual(saved.Workspaces[0].Search, override) || saved.Workspaces[0].OCR == nil || saved.Workspaces[0].OCR.Language != "ind+eng" {
		t.Fatalf("the settings edited in the file were lost: %+v", saved.Workspaces[0])
	}
	if run := h.app.sess.Config; run.Search.Tokenizer != "unicode" || run.OCRLanguage() != "ind+eng" {
		t.Fatalf("the session does not run with them: %+v", run.Search)
	}

	// The reverse: an override removed from the file is not written back.
	h.keys("ctrl+s")
	h.until("machine detection", func() bool { return h.app.screen == scrSetup && h.app.setup.det.Done })
	edited = w.saved()
	edited.Workspaces[0].Search, edited.Workspaces[0].OCR = nil, nil
	if err := config.Save(w.cfgPath, edited); err != nil {
		t.Fatal(err)
	}
	h.confirmSetup()
	h.until("the refusal", func() bool { return !h.app.setup.saving && h.app.setup.errText != "" })
	if strings.Contains(oneLine(h.screen()), "settings of its own") {
		t.Fatalf("the removed settings are still shown:\n%s", h.screen())
	}
	h.confirmSetup()
	h.untilChat()
	if got := w.saved().Workspaces[0]; got.HasOverrides() {
		t.Fatalf("removed settings were written back: %+v", got)
	}
}
