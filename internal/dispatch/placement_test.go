package dispatch

import (
	"os"
	"path/filepath"
	"testing"

	"rkit/internal/testkit"
)

func TestSharedTabCountsAllPanesButOnlySplitsOwnedOnes(t *testing.T) {
	dir := dispatchFixture(t)
	t.Setenv("RKIT_TAB_PANES", "2")
	testkit.Command(t, filepath.Join(os.Getenv("HOME"), "herdr"), `#!/bin/sh
case "$1 $2" in
  "tab list") echo '{"result":{"tabs":[{"tab_id":"full","label":"review"},{"tab_id":"free","label":"review"}]}}' ;;
  "pane list") echo '{"result":{"panes":[{"tab_id":"full","pane_id":"other"},{"tab_id":"full","pane_id":"one"},{"tab_id":"free","pane_id":"two","terminal_id":"new"}]}}' ;;
  "pane layout") echo '{}' ;;
  "pane split") printf '{"result":{"pane":{"pane_id":"split-%s"}}}\n' "$3" ;;
  *) exit 1 ;;
esac
`)
	second := object{"tab_id": "free", "pane_id": "two", "purpose": "worker", "terminal_id": "old"}
	data := object{
		"tabs":  []any{object{"tab_id": "full", "role": "review"}, object{"tab_id": "free", "role": "review"}},
		"panes": []any{object{"tab_id": "full", "pane_id": "one", "purpose": "worker"}, second},
	}
	r := request{dir: dir}
	if pane, tab, err := r.shared(seat{}, "workspace", "review", data); err != nil || pane != "" || tab != "" {
		t.Fatalf("split a full tab or a replaced terminal: pane=%q tab=%q err=%v", pane, tab, err)
	}
	second["terminal_id"] = "new"
	if pane, tab, err := r.shared(seat{}, "workspace", "review", data); err != nil || pane != "split-two" || tab != "free" {
		t.Fatalf("expected the available worker pane: pane=%q tab=%q err=%v", pane, tab, err)
	}
}
