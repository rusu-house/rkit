package hooks

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGuardPushBranch(t *testing.T) {
	home := guardHome(t)
	onMain, onTopic := filepath.Join(home, "mainrepo"), filepath.Join(home, "topicrepo")
	for _, dir := range []string{onMain, onTopic} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "a.go"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		guardGit(t, dir, "init", "-q", "-b", "main")
		guardGit(t, dir, "add", ".")
		guardGit(t, dir, "commit", "-q", "-m", "first")
	}
	guardGit(t, onTopic, "switch", "-q", "-c", "topic")
	for _, tc := range []struct {
		cwd, cmd string
		want     int
	}{
		{onMain, "git push", 2},
		{onMain, "git -c core.hooksPath=/dev/null push origin HEAD", 2},
		{onMain, "git push origin topic", 0},
		{onMain, "git switch -c fix && git push -u origin HEAD", 0},
		{onMain, "git checkout -b fix && git add . && git commit -m x && git push", 0},
		{onMain, "git checkout main -- a.go && git push", 2},
		{onTopic, "git push", 0},
		{onTopic, "git add a.go && git commit -m x && git push -u origin topic", 0},
		{onTopic, "git switch main && git push origin HEAD", 2},
		{onTopic, "git checkout main && git merge topic && git push", 2},
		{onTopic, "git checkout main -- a.go && git push", 0},
		{onTopic, "git switch main && git switch -c fix && git push", 0},
		{onTopic, "git switch main && cd sub && git push", 2},
		{onTopic, "cd sub && git switch main && cd .. && git push", 2},
		{onMain, "git switch -c fix && cd sub && git push", 0},
		{onTopic, "git -C ~/mainrepo push", 2},
		{onTopic, "git -C sub -c color.ui=never -C ../../mainrepo push", 2},
		{onTopic, "cd ~/mainrepo && git push", 2},
		{onTopic, "cd ~/mainrepo && git push origin topic", 0},
		{onMain, "git -C ~/topicrepo push", 0},
		{onMain, "git -C sub --no-pager -C ../../topicrepo push", 0},
		{onMain, "cd \"$DIR\" && git push", 0},
		{onTopic, "git push origin \"$BRANCH\"", 0},
		{onMain, "git push origin \"$BRANCH\"", 2},
		{onMain, "git push --dry-run", 0},
	} {
		event := object{"cwd": tc.cwd, "tool_input": object{"command": tc.cmd}}
		if got := guard(event, nil); got != tc.want {
			t.Errorf("%s in %s: %d, want %d", tc.cmd, filepath.Base(tc.cwd), got, tc.want)
		}
	}
}

func TestGuardReadsExpandedDocuments(t *testing.T) {
	guardHome(t)
	const force = "git push --force origin topic"
	for cmd, want := range map[string]int{
		"cat > guide.md <<EOF\nRun `" + force + "`\nEOF":                  2,
		"cat > guide.md <<EOF\nRun $(" + force + ")\nEOF":                 2,
		"cat > guide.md <<EOF\nRun `git reset --hard`\nEOF":               2,
		"cat > guide.md <<'EOF'\nRun `" + force + "`\nEOF":                0,
		"cat > guide.md <<\\EOF\nRun `" + force + "`\nEOF":                0,
		"cat > guide.md <<EOF\nRun " + force + "\nEOF":                    0,
		"cat > guide.md <<EOF\nRun `git status`\nEOF\ngit status":         0,
		"cat > guide.md <<EOF\n# $(" + force + ")\nEOF":                   2,
		"cat > guide.md <<EOF\nDate: $(date)\n" + force + "\nEOF":         0,
		"cat > guide.md <<EOF\nDate: `date`\nrm -rf build\nEOF":           0,
		"cat > guide.md <<EOF\n```bash\n" + force + "\n```\nEOF":          2,
		"cat > guide.md <<EOF\n```\ngit status\n```\nEOF":                 0,
		"cat > guide.md <<EOF\nTotal: $((1 + 2)) \\$(" + force + ")\nEOF": 0,
		"cat > guide.md <<EOF\n$(date +%s) $(echo a; " + force + ")\nEOF": 2,
	} {
		event := object{"session_id": cmd, "cwd": t.TempDir(), "tool_input": object{"command": cmd}}
		if got := guard(event, nil); got != want {
			t.Errorf("%q: %d, want %d", cmd, got, want)
		}
	}
}
