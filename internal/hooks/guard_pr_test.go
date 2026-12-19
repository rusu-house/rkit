package hooks

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestGuardPR(t *testing.T) {
	home := guardHome(t)
	dir, other := filepath.Join(home, "demo"), filepath.Join(home, "other")
	for _, d := range []string{dir, other} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
		guardGit(t, d, "init", "-q", "-b", "topic")
	}
	guardGit(t, dir, "remote", "add", "origin", "https://github.com/example/demo.git")
	finished := false
	check := func(want int, cwd string, commands ...string) {
		t.Helper()
		for _, cmd := range commands {
			event := object{"cwd": cwd, "tool_input": object{"command": cmd}}
			got := guardPR(event, func(at, base string) error {
				if at != dir {
					t.Errorf("%s: checked %s", cmd, at)
				}
				if finished && base != "release" {
					return nil
				}
				return errors.New("Review incomplete.")
			})
			if got != want {
				t.Errorf("%s in %s: %d, want %d", cmd, filepath.Base(cwd), got, want)
			}
		}
	}
	const create = "gh pr create --fill"
	check(0, dir, create)
	guardGit(t, dir, "config", "rkit.review", "true")
	check(2, dir, create, "git push -u origin topic && "+create, "URL=$("+create+")", "bash -c '"+create+"'", "GH_TOKEN=x "+create,
		"gh -R example/demo pr new --fill", "gh pr -R example/demo create --fill", create+" --dry-run=false", create+" --dry-run=0", create+" --dry-run=$DRY_RUN", create+" -R $REPO", "cd \"$DIR\" && "+create)
	check(2, other, "cd ~/demo && "+create)
	for _, url := range []string{"https://github.com/example/demo/", "git@github.com:example/demo.git", "ssh://git@github.com/Example/demo"} {
		guardGit(t, dir, "remote", "set-url", "origin", url)
		check(2, dir, create+" -R example/demo", create+" -R https://github.com/example/demo/")
		check(0, dir, create+" -R example/another")
	}
	check(0, dir, "gh pr view", "git push -u origin topic", "git commit -m '"+create+"'", "cat > a.md <<'EOF'\n"+create+"\nEOF",
		create+" --dry-run", create+" --dry-run=true", "gh pr create --help", create+" --dry-run=1", create+" -R example/another", "cd ~/other && "+create)
	finished = true
	check(2, dir, create+" --base release", create+" --base=release", create+" -B release", create+" -dBrelease")
	check(0, dir, create, create+" --title 'a --head b'", "git push -u origin topic && "+create)
	guardGit(t, dir, "remote", "add", "upstream", "https://github.com/team/demo.git")
	check(2, dir, create, create+" -R team/demo", create+" -R $REPO")
	check(0, dir, create+" -R example/demo", create+" -R example/another")
	guardGit(t, dir, "remote", "remove", "upstream")
	guardGit(t, dir, "remote", "set-url", "--push", "origin", "https://github.com/me/demo.git")
	check(2, dir, create, create+" -R me/demo", create+" -R example/demo")
	guardGit(t, dir, "config", "--unset", "remote.origin.pushurl")
	check(0, dir, create)
	check(2, dir, "git commit -am more && git push && "+create, "git switch -c more && "+create,
		create+" --head topic", create+" --head=topic", create+" -H example:topic", create+" -dH topic", create+" -fHtopic", "git push -u origin topic && "+create+" --head topic")
}
