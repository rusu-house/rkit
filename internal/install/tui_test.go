package install

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"rkit/internal/config"
	"rkit/internal/core"
)

func testMenu(t *testing.T, agents ...string) (*menu, string) {
	t.Helper()
	home := isolatedHome(t)
	bin := filepath.Join(home, "bin")
	dir := filepath.Join(home, "work")
	for _, path := range []string{bin, dir} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	for _, id := range agents {
		if err := os.WriteFile(filepath.Join(bin, id), []byte("#!/bin/sh\n: > \"$HOME/ran\"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := integrations()
	if err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(home, "ran")) {
		t.Fatal("discovery executed a host")
	}
	return &menu{dir: dir, rows: rows}, home
}

func press(m *menu, keys string) menuAction {
	var reader keyReader
	for _, b := range []byte(keys) {
		if key := reader.read(b); key != 0 {
			if action := m.key(key); action != menuContinue {
				return action
			}
		}
	}
	return menuContinue
}

const (
	up    = "\033[A"
	down  = "\033[B"
	right = "\033[C"
	left  = "\033[D"
)

func TestTUISelectionAndCancel(t *testing.T) {
	m, home := testMenu(t, "codex", "pi")
	before := files(t, home)
	press(m, " \r")
	if len(m.picked) != 0 || m.page == previewPage || m.message == "" {
		t.Fatal("selected missing host")
	}
	press(m, down+" "+down+" ")
	if view := m.render(); strings.Count(view, "AGENTS.md") != 1 || !strings.Contains(view, "（Codex・Pi）") {
		t.Fatalf("expected one shared destination: %s", view)
	}
	press(m, "\r")
	if view := m.render(); !strings.Contains(view, "Codex  +  Pi") || strings.Count(view, "AGENTS.md") != 1 || !strings.Contains(view, "y 反映") {
		t.Fatal(m.render())
	}
	press(m, down)
	if !strings.Contains(m.render(), "↑↓ 2–8/") {
		t.Fatal("preview did not scroll")
	}
	press(m, up)
	if !strings.Contains(m.render(), "↑↓ 1–7/") {
		t.Fatal("preview did not scroll back")
	}
	if press(m, "\033[200~y\033[201~") != menuContinue {
		t.Fatal("pasted confirmation accepted")
	}
	press(m, left+right)
	if !m.global || len(m.picked) != 0 || m.page == previewPage {
		t.Fatal("scope leaked")
	}
	press(m, left+up+" \r")
	m.dry = true
	if press(m, "y") != menuContinue || strings.Contains(m.render(), "y 反映") {
		t.Fatal("dry-run can apply")
	}
	if press(m, "q") != menuCancel {
		t.Fatal("cancel failed")
	}
	if !maps.Equal(before, files(t, home)) {
		t.Fatal("preview or cancel wrote files")
	}
}

func TestTUIDirectoryArrowsAndLock(t *testing.T) {
	m, _ := testMenu(t, "codex")
	child := filepath.Join(m.dir, "子 project")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	press(m, "d"+down+down+right)
	if !strings.Contains(m.render(), child) {
		t.Fatal(m.render())
	}
	press(m, left+down+down+right+"\r")
	if m.dir != child || m.page != agentPage {
		t.Fatal(m.render())
	}
	m.locked = true
	press(m, right+"\td")
	if m.page != agentPage || m.global || m.dir != child {
		t.Fatal("--dir escaped")
	}
	m.dir += "\033[2J\n"
	if strings.Contains(m.render(), "\033[2J") {
		t.Fatal("unescaped path")
	}
}

func TestTUIProjectScopedAndRepeatable(t *testing.T) {
	m, home := testMenu(t, "claude", "codex", "pi")
	guide := filepath.Join(m.dir, "AGENTS.md")
	personal := "local notes\n"
	if err := os.WriteFile(guide, []byte(personal), 0644); err != nil {
		t.Fatal(err)
	}
	press(m, " "+down+" "+down+" \r")
	if press(m, "y") != menuApply {
		t.Fatal(m.render())
	}
	if err := m.selection().apply(m.preview); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"CLAUDE.md", "AGENTS.md", ".agents/skills/pr/SKILL.md", ".claude/skills/pr/SKILL.md"} {
		if !core.IsFile(filepath.Join(m.dir, name)) {
			t.Errorf("missing %s", name)
		}
	}
	for _, name := range []string{".agents", ".local", ".config", ".claude", ".codex", ".pi", "ran"} {
		if exists(filepath.Join(home, name)) {
			t.Errorf("project mode wrote %s", name)
		}
	}
	data, err := os.ReadFile(guide)
	if err != nil || !strings.HasSuffix(string(data), personal) || strings.Count(string(data), agentsBlock.begin) != 1 || strings.Contains(string(data), home) {
		t.Fatal("lost notes, embedded HOME or wrote duplicate instructions")
	}
	before := files(t, home)
	press(m, left+"\r")
	if view := m.render(); !strings.Contains(view, "変更はありません。") || strings.Contains(view, "y 反映") || press(m, "y") != menuContinue {
		t.Fatal(m.render())
	}
	if !maps.Equal(before, files(t, home)) {
		t.Fatal("repeat changed files")
	}
}

func TestTUIProtectsPersonalFiles(t *testing.T) {
	for _, scenario := range []string{"symlink", "personal", "changed", "home", "overlap", "missing", "invalid block"} {
		t.Run(scenario, func(t *testing.T) {
			m, home := testMenu(t, "codex")
			guide := filepath.Join(m.dir, "AGENTS.md")
			var err error
			switch scenario {
			case "symlink":
				err = os.Symlink(home, filepath.Join(m.dir, ".agents"))
			case "personal":
				err = os.MkdirAll(filepath.Join(m.dir, ".agents/skills/pr"), 0700)
			case "changed":
				press(m, down+" \r")
				err = os.WriteFile(guide, []byte("new notes"), 0600)
			case "home":
				m.dir = home
			case "overlap":
				t.Setenv("RKIT_SKILLS_DIR", filepath.Join(m.dir, ".agents/skills"))
			case "missing":
				t.Setenv("PATH", m.dir)
			case "invalid block":
				err = os.WriteFile(guide, []byte(agentsBlock.begin+"\n"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			before := files(t, home)
			if scenario == "changed" {
				if m.page != previewPage || m.selection().apply(m.preview) == nil {
					t.Fatal("accepted stale preview")
				}
			} else {
				press(m, down+" \r")
				if m.page == previewPage || m.message == "" {
					t.Fatal(m.render())
				}
			}
			if !maps.Equal(before, files(t, home)) {
				t.Fatal("changed files on refusal")
			}
		})
	}
}

func TestTUIUserSetupPreservesSettings(t *testing.T) {
	m, home := testMenu(t, "claude", "codex", "pi")
	before := files(t, home)
	press(m, right+down+" \r")
	if !m.global || m.page != previewPage || !maps.Equal(before, files(t, home)) {
		t.Fatal(m.render())
	}
	if err := m.selection().apply(m.preview); err != nil {
		t.Fatal(err)
	}
	path, err := config.Path()
	if err != nil || path == "" {
		t.Fatal("no initial config", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	kinds, err := (options{agent: "configured"}).kinds()
	if err != nil || !slices.Equal(kinds, []string{"codex"}) {
		t.Fatal(kinds, err)
	}
	rows, err := integrations()
	if err != nil || !rows[1].linked || rows[2].linked {
		t.Fatal(rows, err)
	}
	press(m, left+" "+down+" \r")
	if err := m.selection().apply(m.preview); err != nil {
		t.Fatal(err)
	}
	rows, err = integrations()
	if err != nil || !rows[1].linked || !rows[2].linked || rows[0].linked {
		t.Fatal(rows, err)
	}
	if current, err := os.ReadFile(path); err != nil || string(current) != string(data) {
		t.Fatal("replaced user settings")
	}
	if exists(filepath.Join(home, "ran")) {
		t.Fatal("host executed")
	}
}

func TestTUIRejectsNestedUserDestinations(t *testing.T) {
	for _, tc := range []struct{ agent, key, dir string }{
		{"claude", "CLAUDE_CONFIG_DIR", ".claude"},
		{"pi", "PI_CODING_AGENT_DIR", ".agents"},
		{"codex", "PI_CODING_AGENT_DIR", ".agents"},
		{"codex", "RKIT_SKILLS_DIR", ".agents/skills/retro"},
		{"codex", "CODEX_HOME", "."},
		{"claude", "CLAUDE_HOME", ".claude/skills/branch"},
	} {
		t.Run(tc.key+"-"+tc.agent, func(t *testing.T) {
			m, home := testMenu(t, tc.agent)
			t.Setenv(tc.key, filepath.Join(m.dir, tc.dir))
			before := files(t, home)
			m.picked = []string{tc.agent}
			press(m, "\r")
			if m.page == previewPage || m.message == "" || !maps.Equal(before, files(t, home)) {
				t.Fatal("offered a user-wide write in project mode")
			}
		})
	}
}

func TestTUIRespectsCurrentPointer(t *testing.T) {
	m, home := testMenu(t, "codex", "pi")
	press(m, right+down+" \r")
	if err := m.selection().apply(m.preview); err != nil {
		t.Fatal(err)
	}
	old, err := config.Path()
	if err != nil {
		t.Fatal(err)
	}
	current := filepath.Join(home, "current.json")
	if err := core.AtomicJSON(current, config.SingleAgent("pi")); err != nil {
		t.Fatal(err)
	}
	if err := core.AtomicJSON(config.Pointer(), object{"config_path": current}); err != nil {
		t.Fatal(err)
	}
	press(m, left+" "+down+" \r")
	if m.page != previewPage {
		t.Fatal(m.message)
	}
	if err := m.selection().apply(m.preview); err != nil {
		t.Fatal(err)
	}
	if got, err := config.Path(); err != nil || got != current {
		t.Fatalf("changed current pointer to %s (old %s): %v", got, old, err)
	}
	_, share, _ := homeAndShare()
	if saved, err := readProfile(share); err != nil || saved.config != current {
		t.Fatal("stale install profile", err)
	}
}

func TestSetupRefusesShadowedConfig(t *testing.T) {
	home := isolatedHome(t)
	t.Setenv("PATH", home)
	_, share, _ := homeAndShare()
	shadow := filepath.Join(share, "rkit.local.json")
	if err := core.AtomicJSON(shadow, object{"review_selection": "all"}); err != nil {
		t.Fatal(err)
	}
	clean := filepath.Join(home, "copy.json")
	if err := core.AtomicJSON(clean, config.SingleAgent("pi")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RKIT_CONFIG", clean)
	before := files(t, home)
	for _, dry := range []bool{true, false} {
		if err := (options{agent: "configured", dry: dry}).install(); err == nil || !strings.Contains(err.Error(), shadow) {
			t.Fatalf("failed to identify the old settings file: %v", err)
		}
		if !maps.Equal(before, files(t, home)) {
			t.Fatal("wrote files while a conflicting default was in place")
		}
	}
	if err := os.Rename(shadow, shadow+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := (options{agent: "configured"}).install(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RKIT_CONFIG", "")
	if cfg, err := config.Load(); err != nil || config.Orchestrator(cfg)["agent"] != "pi" {
		t.Fatal("installed configuration unusable", err)
	}
}

func TestTUIUserSkillLinks(t *testing.T) {
	for _, linked := range []string{"dangling", "dangling parent", "existing", "separate"} {
		t.Run(linked, func(t *testing.T) {
			m, home := testMenu(t, "codex")
			user := filepath.Join(home, ".agents", "skills")
			target := filepath.Join(m.dir, ".agents", "skills")
			switch linked {
			case "dangling parent":
				user, target = filepath.Dir(user), filepath.Dir(target)
			case "separate":
				target = filepath.Join(home, "personal")
			}
			if linked == "existing" || linked == "separate" {
				if err := os.MkdirAll(target, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.MkdirAll(filepath.Dir(user), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, user); err != nil {
				t.Fatal(err)
			}
			before := files(t, home)
			press(m, down+" \r")
			if (linked == "separate") != (m.page == previewPage) || !maps.Equal(before, files(t, home)) {
				t.Fatalf("user destination %s: reviewing %v, %s", linked, m.page == previewPage, m.message)
			}
		})
	}
}

func TestWelcomeOffersLaunchOnlyAtStart(t *testing.T) {
	m, home := testMenu(t, "codex", "pi")
	path := filepath.Join(home, "settings.json")
	t.Setenv("RKIT_CONFIG", path)
	if err := core.AtomicJSON(path, config.SingleAgent("codex")); err != nil {
		t.Fatal(err)
	}
	m.offerLauncher()
	if !strings.Contains(m.render(), "› ▶  Codex を起動") {
		t.Fatal(m.render())
	}
	before := files(t, home)
	press(m, down+down+" ")
	if m.canLaunch() || !slices.Equal(m.picked, []string{"codex"}) {
		t.Fatal(m.render())
	}
	press(m, right)
	if m.canLaunch() || !m.global {
		t.Fatal(m.render())
	}
	press(m, left+up+up)
	if press(m, "\r") != menuLaunch {
		t.Fatal("launch did not return to main")
	}
	if !maps.Equal(before, files(t, home)) {
		t.Fatal("menu ran a host or wrote files")
	}
}

func TestWelcomeCannotLaunchAnUnconfirmedAgent(t *testing.T) {
	m, home := testMenu(t, "codex", "pi")
	path := filepath.Join(home, "settings.json")
	t.Setenv("RKIT_CONFIG", path)
	set := func(id string) {
		if err := core.AtomicJSON(path, config.SingleAgent(id)); err != nil {
			t.Fatal(err)
		}
	}
	set("claude")
	m.offerLauncher()
	if m.canLaunch() {
		t.Fatal("offered missing agent")
	}
	set("pi")
	m.offerLauncher()
	if !m.canLaunch() {
		t.Fatal("missing launch action")
	}
	set("codex")
	if press(m, "\r") != menuContinue || m.message == "" {
		t.Fatal("launched a different host")
	}
	if press(m, "\033[200~\r\033[201~") != menuContinue {
		t.Fatal("pasted newline launched the agent")
	}
	press(m, right+left)
	m.dir = filepath.Join(m.dir, "another")
	if m.canLaunch() {
		t.Fatal("offered launch outside the starting directory")
	}
}
