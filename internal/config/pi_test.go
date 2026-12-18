package config

import "testing"

func TestPiEffortOverride(t *testing.T) {
	reg := object{"roles": object{"investigator": object{"profile": "investigate"}}, "profiles": object{"investigate": []any{object{"kind": "codex"}}}}
	seat, err := selection(object{"agent": "pi", "effort": "off"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	cfg := object{"workers": object{"investigator": []any{seat}}}
	for _, kind := range []string{"codex", "claude"} {
		if _, err := ResolveWith(reg, cfg, "", "investigator", "", kind, "", ""); err == nil {
			t.Fatal("forwarded off to", kind)
		}
		if _, err := ResolveWith(reg, cfg, "", "investigator", "", kind, "", "high"); err != nil {
			t.Fatal(err)
		}
	}
}
