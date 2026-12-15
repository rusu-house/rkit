package delivery

import (
	"path/filepath"
	"rkit/internal/adapter"
	"rkit/internal/config"
	"slices"
	"strings"
	"testing"
)

func TestLaunchPreview(t *testing.T) {
	args := []string{"agent", "{}", "]", "!", "two words", "", "user's"}
	if got, want := launchPreview(args), "agent {} ] ! 'two words' '' 'user'\\''s'"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := quote("config{a,b}"); got != "'config{a,b}'" {
		t.Fatalf("hook path was not quoted: %q", got)
	}
}

func TestAdapterInstallAndLaunch(t *testing.T) {
	t.Setenv("RKIT_FAKE_AGENT", "1")
	t.Setenv("HERDR_ENV", "1")
	for _, id := range adapter.Names() {
		target, err := installers.Require(id)
		if err != nil || target.apply == nil || target.block == (marks{}) {
			t.Fatalf("missing installer for %s: %v", id, err)
		}
		argv, _, _, err := (launcher{}).native(object{"agent": id})
		if err != nil || len(argv) == 0 || argv[0] != adapter.Lookup(id).Program {
			t.Fatalf("%s: %v %v", id, argv, err)
		}
	}
	for _, test := range []struct {
		id         string
		rest, want []string
	}{
		{"claude", []string{"--model", "m"}, []string{"claude", "--model", "m", "--effort", "high", "--resume", "session"}},
		{"codex", []string{"-mm", "--", "--model", "user value"}, []string{"codex", "--model", "m", "-c", "model_reasoning_effort=\"high\"", "--no-daemon", "--enable", "hooks", "-s", "workspace-write", "-a", "on-request", "resume", "session", "--", "--model", "user value"}},
	} {
		got, _, _, err := (launcher{rest: test.rest, resume: "session"}).native(object{"agent": test.id, "effort": "high"})
		if err != nil || !slices.Equal(got, test.want) {
			t.Errorf("%s: got %q %v", test.id, got, err)
		}
	}
	if _, _, _, err := (launcher{}).native(object{"agent": "unregistered"}); err == nil {
		t.Fatal("unknown program accepted")
	}
	for _, bad := range [][]string{nil, {"codex", "codex"}, {"unknown"}, {"all"}, {"generic"}} {
		if _, err := selectedAgents(bad); err == nil {
			t.Errorf("accepted invalid profile %v", bad)
		}
	}
	ids, err := (options{agent: "claude,codex"}).kinds()
	if err != nil || !slices.Equal(ids, []string{"claude", "codex"}) {
		t.Fatalf("update changed the installed set: %v %v", ids, err)
	}
}

func TestAdapterProfiles(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("RKIT_ROOT", root)
	for _, tc := range []struct{ name, install, lead, implement, review, advise, adviser string }{
		{"codex", "codex", "codex", "codex", "codex", "codex", "gpt-6.3-astra"},
		{"claude", "claude", "claude", "claude", "claude", "claude", "fable"},
		{"mixed", "claude codex", "claude", "codex", "codex claude", "codex", "gpt-6.3-astra"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("RKIT_CONFIG", filepath.Join(root, "examples", tc.name+".json"))
			kinds, err := (options{agent: "configured"}).kinds()
			if err != nil || strings.Join(kinds, " ") != tc.install {
				t.Fatalf("install: %v %v", kinds, err)
			}
			local, err := config.Load()
			if err != nil {
				t.Fatal(err)
			}
			args, _, _, err := (launcher{}).native(config.Orchestrator(local))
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
					got = append(got, str(seat["kind"]))
				}
				if strings.Join(got, " ") != want {
					t.Errorf("%s: got %v, want %s", profile, got, want)
				}
				if profile == "advise" && (len(seats) != 1 || str(seats[0]["model"]) != tc.adviser || str(seats[0]["effort"]) != "high") {
					t.Errorf("advise: got %v, want %s high", seats, tc.adviser)
				}
			}
		})
	}
}
