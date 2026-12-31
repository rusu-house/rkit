package install

import (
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

func TestUpgradeRetiresOptionalAssets(t *testing.T) {
	home := isolatedHome(t)
	t.Setenv("PATH", home)
	share := os.Getenv("RKIT_ROOT")
	dir := filepath.Join(home, ".claude")
	install := func() {
		t.Helper()
		if err := (options{agent: "all"}).install(); err != nil {
			t.Fatal(err)
		}
	}
	install()
	baseline := filepath.Join(dir, ".rkit-file-baseline.json")
	originals, err := core.Object(baseline)
	if err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(share, "install-profile.json")
	record, err := core.Object(profile)
	if err != nil {
		t.Fatal(err)
	}
	// Model a previous release, including an original file and a user edit.
	for _, file := range []string{"workflows/onboarding.js", "workflows/review-verify.js", "output-styles/old.md"} {
		name := "claude/" + file
		if exists(filepath.Join(dir, file)) || exists(filepath.Join(share, name)) {
			t.Fatalf("new install still ships %s", file)
		}
		record["assets"] = append(core.Array(record["assets"]), name)
		originals[file] = nil
		if err := stageFile(filepath.Join(share, name), []byte("bundled"), false); err != nil {
			t.Fatal(err)
		}
		content := "bundled"
		if file == "workflows/review-verify.js" {
			content = "edited"
		}
		if err := stageFile(filepath.Join(dir, file), []byte(content), false); err != nil {
			t.Fatal(err)
		}
	}
	originals["output-styles/old.md"] = []int{109, 105, 110, 101}  // mine
	originals["workflows/review-verify.js"] = []int{111, 108, 100} // old
	record["assets"] = append(core.Array(record["assets"]), "shared/skills/ui/SKILL.md")
	plugin := filepath.Join(share, "shared/skills/ui/SKILL.md")
	if err := stageFile(plugin, []byte("retired skill"), false); err != nil {
		t.Fatal(err)
	}
	managed := filepath.Join(home, ".agents/skills/ui")
	personal := filepath.Join(home, ".pi/agent/skills/ui")
	for _, root := range []string{managed, personal} {
		if exists(root) {
			t.Fatalf("new install still ships %s", root)
		}
		if err := stageFile(filepath.Join(root, "SKILL.md"), []byte("my edits"), false); err != nil {
			t.Fatal(err)
		}
	}
	if err := stageFile(filepath.Join(managed, "rkit-managed"), nil, false); err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string]object{baseline: originals, profile: record} {
		if err := core.AtomicJSON(path, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := (options{agent: "codex"}).install(); err != nil {
		t.Fatal(err)
	}
	if got, err := old(filepath.Join(dir, "workflows/onboarding.js")); err != nil || got != "bundled" {
		t.Fatal("partial update touched the other adapter", got, err)
	}
	pending, err := readProfile(share)
	if err != nil || len(pending.pending["claude"]) != 3 || len(pending.pending["pi"]) != 1 ||
		pending.pending["pi"]["shared/skills/ui/SKILL.md"] == "" || pending.pending["codex"] != nil {
		t.Fatal("pending retirement records must match the adapter's installed files", err, pending.pending)
	}
	if exists(plugin) {
		t.Fatal("retired skill remains discoverable by the plugin")
	}
	if err := (options{agent: "claude"}).install(); err != nil {
		t.Fatal(err)
	}
	if exists(plugin) || exists(filepath.Join(share, "claude/workflows/onboarding.js")) {
		t.Fatal("separate upgrades left retired plugin files active")
	}
	install()
	install()
	if profile, err := readProfile(share); err != nil || len(profile.pending) != 0 {
		t.Fatal("retirement metadata remained after upgrading all adapters", err)
	}
	saved, err := core.Object(baseline)
	if err != nil || len(core.Array(saved["workflows/review-verify.js"])) != 3 {
		t.Fatal("lost the backup of a file edited after installation", err)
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
	if err := stageFile(filepath.Join(share, name), []byte("previous"), false); err != nil {
		t.Fatal(err)
	}
	record, err := core.Object(profilePath(share))
	if err != nil {
		t.Fatal(err)
	}
	record["assets"] = append(core.Array(record["assets"]), name)
	if err := core.AtomicJSON(profilePath(share), record); err != nil {
		t.Fatal(err)
	}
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
	originals[file] = []int{109, 105, 110, 101}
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
	i := slices.IndexFunc(p.normal, func(c change) bool { return c.path == path })
	if i < 0 {
		t.Fatal("missing restoration")
	}
	p.normal, p.last = p.normal[:i], nil
	if err := p.commit(false); err != nil {
		t.Fatal(err)
	}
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
	if err := stageFile(path, []byte("old skill"), false); err != nil {
		t.Fatal(err)
	}
	record, err := core.Object(profilePath(share))
	if err != nil {
		t.Fatal(err)
	}
	record["assets"] = append(core.Array(record["assets"]), name)
	if err := core.AtomicJSON(profilePath(share), record); err != nil {
		t.Fatal(err)
	}
	previous, err := readProfile(share)
	if err != nil {
		t.Fatal(err)
	}
	var p plan
	req := installation{home: home, share: share, binary: core.InstalledBin(home)}
	if err := req.plan(&p, []string{"codex"}, previous); err != nil {
		t.Fatal(err)
	}
	// Simulate interruption just before deletion, regardless of the
	// permissions of the user running the test.
	i := slices.IndexFunc(p.normal, func(c change) bool { return c.kind == removeFile && c.path == path })
	if i < 0 {
		t.Fatal("missing retirement")
	}
	p.normal, p.last = p.normal[:i], nil
	if err := p.commit(false); err != nil {
		t.Fatal(err)
	}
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
