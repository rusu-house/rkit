package shell

import (
	"reflect"
	"strings"
	"testing"
)

func TestReadPush(t *testing.T) {
	const push = "git push --force origin main"
	for _, command := range []string{
		"cat > msg.txt <<'E'\n" + push + "\nE\ngit commit -F msg.txt",
		"S=/tmp/x; cat > \"$S/note.md\" <<'E'\n" + push + "\nE",
		"cat > a.md <<-'E'\n\t" + push + "\n\tE\npython3 lint.py",
		"cat > a.md <<'E'\n" + push + "\nE\ngit add a.md && git commit -q -F a.md; gh pr create --body-file a.md",
		"cat > run.sh <<'E'\n" + push + "\nE\nbash run.sh",
		"echo " + push,
		"git commit -m 'git push'",
		"git stash push",
		"git push origin a && git push origin b",
		"cd \"$DIR\" && git push",
		"git -C ~other push",
	} {
		if p := ReadPush(command); p != nil {
			t.Errorf("%q: %+v", command, p)
		}
	}
	for command, dir := range map[string]string{
		"git push":                              "/work",
		"cat > msg.txt <<'E'\ntext\nE\n" + push: "/work",
		"git add a.go && git commit -m fix && git push -u origin topic": "/work",
		"git -c core.hooksPath=/dev/null push -u origin topic":          "/work",
		"cd sub && git push origin topic":                               "/work/sub",
		"cd sub; GIT_TRACE=1 git -C ../other push":                      "/work/other",
		"cd sub; git -C first -c color.ui=never -C second push":         "/work/sub/first/second",
		"git --git-dir=custom -C sub --no-pager push":                   "/work/sub",
		"cd /repo && git --no-pager push":                               "/repo",
	} {
		if p := ReadPush(command); p == nil || p.Tree("/work") != dir {
			t.Errorf("ReadPush(%q) = %+v, want tree %q", command, p, dir)
		}
	}
}

func TestPushOptionsAndRefspecs(t *testing.T) {
	for _, tc := range []struct {
		args string
		want Push
	}{
		{"--force --no-force --dry origin topic", Push{DryRun: true, Operands: []string{"origin", "topic"}}},
		{"--for --pr origin topic", Push{Operands: []string{"origin", "topic"}}}, // ambiguous
		{"--mirror --no-mirror --all origin", Push{Bulk: true, Operands: []string{"origin"}}},
		{"--mirror --no-all origin", Push{Bulk: true, Operands: []string{"origin"}}},
		{"-fno opt --repo=value --push-option -d origin topic", Push{Force: true, DryRun: true, Operands: []string{"origin", "topic"}}},
		{"-ofoo --tags --prune --delete origin topic", Push{Tags: true, Prune: true, Delete: true, Operands: []string{"origin", "topic"}}},
		{"--end-of-options origin -dn +:", Push{Force: true, Bulk: true, Operands: []string{"origin", "-dn", "+:"}}},
		{"-- +repo topic", Push{Operands: []string{"+repo", "topic"}}},
	} {
		if got := PushOf(strings.Fields(tc.args)); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("PushOf(%q) = %+v, want %+v", tc.args, got, tc.want)
		}
	}
}
