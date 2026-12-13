package adapter

import (
	"regexp"
	"slices"
	"testing"
)

func TestAdapterCatalog(t *testing.T) {
	t.Setenv("AI_HARNESS_FAKE_AGENT", "1")
	valid := regexp.MustCompile("^[a-z][a-z0-9-]*$")
	seen := map[string]bool{"generic": true, "all": true, "configured": true}
	sessions := map[string]bool{}
	for _, id := range Names() {
		p := Lookup(id)
		if !valid.MatchString(id) || seen[id] || p.ID != id || p.Program == "" || p.Herdr == "" {
			t.Errorf("invalid or duplicate registration: %q", id)
		}
		seen[id] = true
		if p.Resume != "" {
			args := p.Launch(Launch{Session: "session"})
			if len(args) < 2 || !slices.Equal(args[len(args)-2:], []string{p.Resume, "session"}) {
				t.Errorf("inconsistent resume arguments for %s: %q", id, args)
			}
		}
		if p.SessionEnv != "" {
			if sessions[p.SessionEnv] {
				t.Fatalf("shared session variable %q", p.SessionEnv)
			}
			sessions[p.SessionEnv] = true
		}
	}
	if slices.Contains(Native(), "fake") {
		t.Fatal("test agent included in default installation")
	}
	if Lookup("generic").ID != "" {
		t.Fatal("placement mode became a native agent")
	}
	if _, err := (Bindings[int]{}).Require(Default()); err == nil {
		t.Fatal("missing binding accepted")
	}
	if _, err := (Bindings[int]{"other": 1}).Require("other"); err == nil {
		t.Fatal("unregistered agent accepted")
	}
}

func TestAdapterSessionIsolation(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "first")
	t.Setenv("CODEX_THREAD_ID", "second")
	if got := Sessions(); !slices.Equal(got, []string{"first", "second"}) {
		t.Fatal(got)
	}
	t.Setenv("CLAUDE_HOME", "/other")
	t.Setenv("CLAUDE_PROJECT_DIR", "/other")
	t.Setenv("CODEX_HOME", "/custom")
	t.Setenv("AI_HARNESS_PROJECT_DIR", "/job")
	t.Setenv("AI_HARNESS_HOOK_AGENT", "codex")
	if HookHost().Learnings("/user") != "/custom/ai-harness/learnings" || ProjectDir() != "/job" {
		t.Fatal("hook inherited another product's paths")
	}
	t.Setenv("AI_HARNESS_HOOK_AGENT", "unknown")
	if HookHost().ID != "" {
		t.Fatal("unregistered hook host inherited native defaults")
	}
}
