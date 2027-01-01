package launch

import (
	"os"
	"path/filepath"
	"rkit/internal/agent"
	"rkit/internal/config"
	"rkit/internal/core"
	"rkit/internal/testkit"
	"slices"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	testkit.Isolate()
	os.Exit(m.Run())
}

func TestAdapterLaunch(t *testing.T) {
	t.Setenv("RKIT_FAKE_AGENT", "1")
	t.Setenv("HERDR_ENV", "1")
	for _, id := range agent.Names() {
		argv, _, err := (launcher{}).command(map[string]any{"agent": id})
		if err != nil || len(argv) == 0 || argv[0] != agent.Lookup(id).Program {
			t.Fatalf("%s: %v %v", id, argv, err)
		}
	}
	for _, test := range []struct {
		id         string
		rest, want []string
	}{
		{"pi", []string{"--model", "provider/m"}, []string{"pi", "--model", "provider/m", "--thinking", "high", "--session", "session"}},
		{"pi", []string{"--thinking", "low", "--", "--model"}, []string{"pi", "--session", "session", "--thinking", "low", "--", "--model"}},
		{"pi", []string{"--thinking=off"}, []string{"pi", "--session", "session", "--thinking=off"}},
		{"pi", []string{"--", "--thinking=off"}, []string{"pi", "--thinking", "high", "--session", "session", "--", "--thinking=off"}},
		{"claude", []string{"--model", "m"}, []string{"claude", "--model", "m", "--effort", "high", "--resume", "session"}},
		{"codex", []string{"-mm", "--", "--model", "user value"}, []string{"codex", "--model", "m", "-c", "model_reasoning_effort=\"high\"", "--no-daemon", "--enable", "hooks", "-s", "workspace-write", "-a", "on-request", "resume", "session", "--", "--model", "user value"}},
	} {
		got, _, err := (launcher{rest: test.rest, resume: "session"}).command(map[string]any{"agent": test.id, "effort": "high"})
		if err != nil || !slices.Equal(got, test.want) {
			t.Errorf("%s: got %q %v", test.id, got, err)
		}
	}
	if _, _, err := (launcher{}).command(map[string]any{"agent": "unregistered"}); err == nil {
		t.Fatal("unknown program accepted")
	}
}

func TestCodexLocalOptions(t *testing.T) {
	t.Setenv("HERDR_ENV", "1")
	defaults := []string{"--enable", "hooks", "-s", "workspace-write", "-a", "on-request"}
	for _, test := range []struct {
		rest   []string
		local  bool
		prefix []string
	}{
		{[]string{"--no-daemon"}, true, []string{"codex"}},
		{[]string{"--remote", "server"}, false, []string{"codex"}},
		{[]string{"--remote=server", "--no-daemon"}, false, []string{"codex"}},
		{[]string{"--", "--remote=server", "--no-daemon"}, true, []string{"codex", "--no-daemon"}},
	} {
		want := slices.Concat(test.prefix, defaults, test.rest)
		got, local, err := (launcher{rest: test.rest}).command(object{"agent": agent.Codex})
		if err != nil || local != test.local || !slices.Equal(got, want) {
			t.Errorf("args %q: got %q, local=%v, err=%v; want %q, local=%v", test.rest, got, local, err, want, test.local)
		}
	}
}

func TestAdapterProfiles(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("RKIT_ROOT", root)
	for _, tc := range []struct{ name, lead, implement, review, advise, adviser string }{
		{"codex", "codex", "codex", "codex", "codex", "gpt-6.3-astra"},
		{"claude", "claude", "claude", "claude", "claude", "fable"},
		{"mixed", "claude", "codex", "codex claude", "codex", "gpt-6.3-astra"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("RKIT_CONFIG", filepath.Join(root, "examples", tc.name+".json"))
			local, err := config.Load()
			if err != nil {
				t.Fatal(err)
			}
			args, _, err := (launcher{}).command(config.Orchestrator(local))
			if err != nil || args[0] != tc.lead {
				t.Fatalf("launch: %q %v", args, err)
			}
			for _, profile := range []string{"plan", "integrate", "investigate", "implement", "migrate", "review", "monitor", "advise"} {
				seats, err := config.Resolve("", profile, "", "", "", true)
				if err != nil {
					t.Fatal(err)
				}
				want := tc.lead
				switch profile {
				case "implement":
					want = tc.implement
				case "review":
					want = tc.review
				case "advise":
					want = tc.advise
				}
				var got []string
				for _, seat := range seats {
					got = append(got, core.Str(seat["kind"]))
				}
				if strings.Join(got, " ") != want {
					t.Errorf("%s: got %v, want %s", profile, got, want)
				}
				if profile == "advise" && (len(seats) != 1 || core.Str(seats[0]["model"]) != tc.adviser || core.Str(seats[0]["effort"]) != "high") {
					t.Errorf("advise: got %v, want %s high", seats, tc.adviser)
				}
			}
		})
	}
}

func TestMenuLaunchChecksFinalSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("RKIT_CONFIG", path)
	selection := object{"agent": "pi", "model": "local/model", "effort": "high"}
	if err := core.AtomicJSON(path, object{"orchestrator": selection}); err != nil {
		t.Fatal(err)
	}
	selected, err := (launcher{}).selected("pi")
	if err != nil || selected["agent"] != "pi" || selected["model"] != "local/model" || selected["effort"] != "high" {
		t.Fatal("lost configured launch options", selected, err)
	}
	// The UI has closed. A concurrent setup now changes the orchestrator.
	if err := core.AtomicJSON(path, object{"orchestrator": "claude"}); err != nil {
		t.Fatal(err)
	}
	if got, err := (launcher{}).selected("pi"); err == nil || got != nil {
		t.Fatal("ran an unconfirmed agent")
	}
	if got, err := (launcher{}).selected(""); err != nil || got["agent"] != "claude" {
		t.Fatal("direct launch should use the current settings", got, err)
	}
}
