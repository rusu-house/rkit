package install

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"rkit/internal/core"
)

func TestGenericPlacement(t *testing.T) {
	home := isolatedHome(t)
	guide := filepath.Join(home, "job", "GUIDE.md")
	skills := filepath.Join(home, "job", "skills")
	o := options{agent: "configured"}
	if err := o.parse([]string{"--agent", "generic", "--instructions", guide, "--skills", skills}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := o.place(); err != nil {
			t.Fatal(err)
		}
	}
	text, err := os.ReadFile(guide)
	if err != nil || strings.Count(string(text), instructions("interactive")) != 1 {
		t.Fatalf("expected one copy of the shared instructions: %v", err)
	}
	retro, err := os.ReadFile(filepath.Join(skills, "retro/SKILL.md"))
	if err != nil || !strings.Contains(string(retro), "~/.local/state/rkit/learnings") {
		t.Fatalf("generic learning path: %v", err)
	}
	for _, path := range []string{".claude", ".codex", ".agents", ".local"} {
		if exists(filepath.Join(home, path)) {
			t.Errorf("unexpected installation in %s", path)
		}
	}
	if _, err := o.kinds(); err == nil {
		t.Fatal("generic is not a native agent")
	}
}

func TestUpgradeRemovesRetiredAssets(t *testing.T) {
	home := isolatedHome(t)
	t.Setenv("PATH", home)
	share := os.Getenv("RKIT_ROOT")
	personal := filepath.Join(home, ".claude/rules/security.md")
	if err := stageFile(personal, []byte("personal"), false); err != nil {
		t.Fatal(err)
	}
	install := func(remove bool) {
		t.Helper()
		if err := (options{agent: "all", remove: remove}).install(); err != nil {
			t.Fatal(err)
		}
	}
	install(false)
	retired := filepath.Join(share, "shared/rules/retired.md")
	if err := stageFile(retired, []byte("retired"), false); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(share, "install-profile.json")
	profile, err := core.Object(path)
	if err != nil {
		t.Fatal(err)
	}
	profile["assets"] = append(core.Array(profile["assets"]), "shared/rules/retired.md")
	if err := core.AtomicJSON(path, profile); err != nil {
		t.Fatal(err)
	}
	install(false)
	if exists(retired) {
		t.Error("retired rule remained after upgrade")
	}
	if got, err := old(personal); err != nil || got != string(bundled("shared/rules/security.md")) {
		t.Error("bundled rule not installed", err)
	}
	install(true)
	if got, err := old(personal); err != nil || got != "personal" {
		t.Error("personal rule not restored", got, err)
	}
}

// Model an older installation in which the profile and shared copies
// still include files the current release no longer ships.
func addRetiredAssets(t *testing.T, share string, assets map[string]string) {
	t.Helper()
	path := profilePath(share)
	record, err := core.Object(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range core.SortedKeys(assets) {
		file := filepath.Join(share, name)
		if exists(file) {
			t.Fatalf("new install still ships %s", name)
		}
		if err := stageFile(file, []byte(assets[name]), false); err != nil {
			t.Fatal(err)
		}
		record["assets"] = append(core.Array(record["assets"]), name)
	}
	if err := core.AtomicJSON(path, record); err != nil {
		t.Fatal(err)
	}
}

func addLegacyFiles(t *testing.T, dir, managed, personal string) {
	t.Helper()
	baseline := filepath.Join(dir, ".rkit-file-baseline.json")
	originals, err := core.Object(baseline)
	if err != nil {
		t.Fatal(err)
	}
	// Baselines store the original bytes as JSON number arrays.
	originals["workflows/onboarding.js"] = nil
	originals["workflows/review-verify.js"] = []rune("old")
	originals["output-styles/old.md"] = []rune("mine")
	if err := core.AtomicJSON(baseline, originals); err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{
		filepath.Join(dir, "workflows/onboarding.js"):    "bundled",
		filepath.Join(dir, "workflows/review-verify.js"): "edited",
		filepath.Join(dir, "output-styles/old.md"):       "bundled",
		filepath.Join(managed, "SKILL.md"):               "my edits",
		filepath.Join(personal, "SKILL.md"):              "my edits",
	} {
		if exists(path) {
			t.Fatalf("new install still ships %s", path)
		}
		if err := stageFile(path, []byte(text), false); err != nil {
			t.Fatal(err)
		}
	}
	if err := stageFile(filepath.Join(managed, "rkit-managed"), nil, false); err != nil {
		t.Fatal(err)
	}
}

func TestUpgradeRetiresOptionalAssets(t *testing.T) {
	home := isolatedHome(t)
	t.Setenv("PATH", home)
	share := os.Getenv("RKIT_ROOT")
	dir := filepath.Join(home, ".claude")
	managed := filepath.Join(home, ".agents/skills/ui")
	personal := filepath.Join(home, ".pi/agent/skills/ui")
	install := func(kind string) {
		t.Helper()
		if err := (options{agent: kind}).install(); err != nil {
			t.Fatal(err)
		}
	}
	install("all")
	const skill = "shared/skills/ui/SKILL.md"
	addRetiredAssets(t, share, map[string]string{
		"claude/workflows/onboarding.js":    "bundled",
		"claude/workflows/review-verify.js": "bundled",
		"claude/output-styles/old.md":       "bundled",
		skill:                               "retired skill",
	})
	addLegacyFiles(t, dir, managed, personal)

	install("codex")
	if got, err := old(filepath.Join(dir, "workflows/onboarding.js")); err != nil || got != "bundled" {
		t.Fatal("partial update touched the other adapter", got, err)
	}
	saved, err := readProfile(share)
	if err != nil {
		t.Fatal(err)
	}
	wantClaude := map[string]string{
		"claude/workflows/onboarding.js":    core.Digest("bundled"),
		"claude/workflows/review-verify.js": core.Digest("bundled"),
		"claude/output-styles/old.md":       core.Digest("bundled"),
	}
	wantPi := map[string]string{skill: core.Digest("retired skill")}
	if len(saved.pending) != 2 || !maps.Equal(saved.pending["claude"], wantClaude) || !maps.Equal(saved.pending["pi"], wantPi) {
		t.Fatalf("pending files or backup digests after partial upgrade: %v", saved.pending)
	}
	plugin := filepath.Join(share, skill)
	if exists(plugin) {
		t.Fatal("retired skill remains discoverable by the plugin")
	}
	install("claude")
	if exists(plugin) || exists(filepath.Join(share, "claude/workflows/onboarding.js")) {
		t.Fatal("separate upgrades left retired plugin files active")
	}
	install("all")
	install("all")
	if profile, err := readProfile(share); err != nil || len(profile.pending) != 0 {
		t.Fatal("retirement metadata remained after upgrading all adapters", err)
	}
	baseline, err := os.ReadFile(filepath.Join(dir, ".rkit-file-baseline.json"))
	if err != nil {
		t.Fatal(err)
	}
	var backups map[string][]byte
	if err := json.Unmarshal(baseline, &backups); err != nil {
		t.Fatal(err)
	}
	if got := string(backups["workflows/review-verify.js"]); got != "old" {
		t.Fatalf("backup of edited workflow = %q, want old", got)
	}
	if exists(filepath.Join(share, "claude/workflows/onboarding.js")) {
		t.Fatal("old assets remained after all adapters were updated")
	}
	archives, err := filepath.Glob(filepath.Join(home, ".agents/rkit-skill-backups/*/ui/SKILL.md"))
	if err != nil || len(archives) != 1 || exists(managed) {
		t.Fatalf("managed skill not archived once: %v (%v)", archives, err)
	}
	for _, file := range []string{archives[0], filepath.Join(personal, "SKILL.md")} {
		if data, err := old(file); err != nil || data != "my edits" {
			t.Errorf("missing user edits in %s: %v", file, err)
		}
	}
	for file, want := range map[string]string{"workflows/onboarding.js": "bundled", "workflows/review-verify.js": "edited", "output-styles/old.md": "mine"} {
		if got, err := old(filepath.Join(dir, file)); err != nil || got != want {
			t.Errorf("%s: got %q, want %q (%v)", file, got, want, err)
		}
	}
}

func TestKnownWorkflowFromAnotherVersionIsNotProof(t *testing.T) {
	dir := core.RealPath(t.TempDir())
	const file = "workflows/review-verify.js"
	data, err := os.ReadFile("../../examples/" + file)
	if err != nil {
		t.Fatal(err)
	}
	name := "claude/" + file
	path := filepath.Join(dir, file)
	if err := stageFile(path, data, false); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{"another adapter's source", string(data)} {
		req := installation{retired: map[string]string{name: core.Digest(source)}}
		var p plan
		before := object{file: []any{1, 2, 3}}
		if err := req.retireClaudeFile(&p, before, dir, name); err != nil {
			t.Fatal(err)
		}
		if len(p.normal) != 0 || before[file] == nil {
			t.Fatal("overwrote an ambiguous installation or forgot the original")
		}
	}
}

func TestRetiredAssetsAtUninstall(t *testing.T) {
	home := isolatedHome(t)
	t.Setenv("PATH", home)
	share := os.Getenv("RKIT_ROOT")
	if err := (options{agent: "claude"}).install(); err != nil {
		t.Fatal(err)
	}
	const name = "shared/skills/ui/SKILL.md"
	addRetiredAssets(t, share, map[string]string{name: "previous"})
	if err := (options{agent: "claude", remove: true}).install(); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(share, name)) || exists(profilePath(share)) {
		t.Fatal("retired plugin asset or profile remained active")
	}
}

func TestRetirementAfterOlderUninstall(t *testing.T) {
	share := core.RealPath(t.TempDir())
	for _, name := range []string{"shared/skills/ui/SKILL.md", "../bad"} {
		if err := core.AtomicJSON(pendingPath(share), object{"claude": object{name: "old"}}); err != nil {
			t.Fatal(err)
		}
		profile, err := readProfile(share)
		if (err != nil) != (name == "../bad") || len(profile.pending) != 0 {
			t.Fatal(name, err, profile.pending)
		}
	}
}

// Interrupt a plan immediately before the given operation, independent of
// the test user's file permissions.
func interruptBefore(t *testing.T, p *plan, kind changeKind, path string) {
	t.Helper()
	i := slices.IndexFunc(p.normal, func(c change) bool { return c.kind == kind && c.path == path })
	if i < 0 {
		t.Fatalf("missing operation %d for %s", kind, path)
	}
	p.normal, p.last = p.normal[:i], nil
	if err := p.commit(false); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreRetiredStyleAfterInterruption(t *testing.T) {
	home := isolatedHome(t)
	t.Setenv("PATH", home)
	share := os.Getenv("RKIT_ROOT")
	dir := filepath.Join(home, ".claude")
	if err := (options{agent: "claude"}).install(); err != nil {
		t.Fatal(err)
	}
	const file = "output-styles/old.md"
	path := filepath.Join(dir, file)
	baseline := filepath.Join(dir, ".rkit-file-baseline.json")
	originals, err := core.Object(baseline)
	if err != nil {
		t.Fatal(err)
	}
	originals[file] = []rune("mine")
	if err := core.AtomicJSON(baseline, originals); err != nil {
		t.Fatal(err)
	}
	if err := stageFile(path, []byte("managed"), false); err != nil {
		t.Fatal(err)
	}
	req := installation{home: home, share: share, retired: map[string]string{"claude/" + file: core.Digest("managed")}}
	var p plan
	if err := req.claudeFiles(&p, dir); err != nil {
		t.Fatal(err)
	}
	interruptBefore(t, &p, writeFile, path)
	var retry plan
	if err := req.claudeFiles(&retry, dir); err != nil {
		t.Fatal(err)
	}
	if err := retry.commit(false); err != nil {
		t.Fatal(err)
	}
	if got, err := old(path); err != nil || got != "mine" {
		t.Fatal("lost original style on retry", got, err)
	}
}

func TestRetryInterruptedRetirement(t *testing.T) {
	home := isolatedHome(t)
	t.Setenv("PATH", home)
	share := os.Getenv("RKIT_ROOT")
	if err := (options{agent: "all"}).install(); err != nil {
		t.Fatal(err)
	}
	name := "shared/skills/ui/SKILL.md"
	path := filepath.Join(share, name)
	addRetiredAssets(t, share, map[string]string{name: "old skill"})
	previous, err := readProfile(share)
	if err != nil {
		t.Fatal(err)
	}
	var p plan
	req := installation{home: home, share: share, binary: core.InstalledBin(home)}
	if err := req.plan(&p, []string{"codex"}, previous); err != nil {
		t.Fatal(err)
	}
	interruptBefore(t, &p, removeFile, path)
	for _, kind := range []string{"codex", "claude"} {
		if err := (options{agent: kind}).install(); err != nil {
			t.Fatal(err)
		}
	}
	if exists(path) {
		t.Fatal("unremoved skill forgotten on retry")
	}
}

func TestAutonomousPlacement(t *testing.T) {
	home := isolatedHome(t)
	guide, skills := filepath.Join(home, "GUIDE.md"), filepath.Join(home, "skills")
	o := options{agent: "generic", instructions: guide, skills: skills, mode: "autonomous", targets: []string{"db/migrations/001.sql"}}
	if err := o.place(); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(guide)
	if err != nil || !strings.Contains(string(text), "# DB マイグレーション") || strings.Contains(string(text), "# API・認証境界") {
		t.Fatalf("unexpected rule selection: %s %v", text, err)
	}
	if entries, err := os.ReadDir(skills); err != nil || len(entries) != 0 {
		t.Fatalf("interactive skills leaked into autonomous mode: %v %v", entries, err)
	}
	personal := filepath.Join(skills, "retro", "SKILL.md")
	if err := stageFile(personal, []byte("personal"), false); err != nil {
		t.Fatal(err)
	}
	o.targets = []string{"src/api/users.go"}
	if err := o.place(); err == nil {
		t.Fatal("accepted a conflicting interactive skill")
	}
	for path, want := range map[string]string{guide: string(text), personal: "personal"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("conflict changed %s: %v", path, err)
		}
	}
}

func TestInstalledAssets(t *testing.T) {
	// A checkout can contain personal settings. Only tracked distribution files
	// belong in the binary, and every tracked skill must ship with its references.
	cmd := exec.Command("git", "ls-files", "-z", "--", ".claude-plugin", "claude", "shared", ":!claude/settings.local.json.example")
	cmd.Dir = "../.."
	data, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
	for _, name := range want {
		if !slices.Contains(manifest, name) {
			t.Errorf("missing from assets.go: %s", name)
		}
	}
	for _, name := range manifest {
		if !slices.Contains(want, name) {
			t.Errorf("unexpected embedded file: %s", name)
		}
	}
}
