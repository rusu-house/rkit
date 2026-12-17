package hooks

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func guardHome(t *testing.T) string {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("RKIT_CONFIG", "")
	t.Setenv("RKIT_RUN_DIR", "")
	t.Setenv("RKIT_STATE_DIR", home)
	t.Setenv("RKIT_BASH_GUARD", "on")
	return home
}

func guardGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	identity := []string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}
	if out, err := exec.Command("git", append(identity, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %s", args, out)
	}
}

func TestGuardBlocksDiscardsExceptNamedFiles(t *testing.T) {
	guardHome(t)
	dir := t.TempDir()
	for _, name := range []string{"a.go", "b.go", "src/c.go", "my docs/d.go", "ci-cd/e.go", "docs (old)/f.go", "#123/g.go", "R & D/h.go", "2025/i.go", "gone/j.go", "staged/k.go"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	guardGit(t, dir, "init", "-q", "-b", "main")
	guardGit(t, dir, "add", ".")
	guardGit(t, dir, "commit", "-q", "-m", "first")
	if err := os.RemoveAll(filepath.Join(dir, "gone")); err != nil {
		t.Fatal(err)
	}
	guardGit(t, dir, "rm", "-q", "-r", "staged")
	cases := map[string]int{
		`git checkout HEAD staged`:                                 2,
		`git checkout HEAD a.go`:                                   0,
		`git checkout 2025&>log`:                                   2,
		`git checkout 2025 &>log`:                                  2,
		`git checkout main 2>log`:                                  0,
		`git checkout --conflict merge main`:                       0,
		`git checkout --conflict=merge main`:                       0,
		`git checkout --conflict merge src`:                        2,
		`git restore --conflict merge a.go`:                        0,
		`echo $(sed 's/)//' a.go); git reset --hard`:               2,
		`v=$(awk -F')' '{print $1}' a.go); git reset --hard`:       2,
		`n=$(echo ")"); git stash clear`:                           2,
		`echo $(grep -c 'a)' a.go) && git checkout .`:              2,
		`(cd src && ls) && git checkout src`:                       2,
		`(cd src && ls) && git restore c.go`:                       2,
		`(cd src && git restore c.go)`:                             0,
		`echo $(git restore src) && cd src`:                        2,
		`GIT_WORK_TREE=/x; cd ` + dir + ` && git checkout -- a.go`: 2,
		`git -C $(pwd) reset --hard`:                               2,
		`git -C $(pwd) clean -fd`:                                  2,
		`git -C $(pwd) checkout .`:                                 2,
		`git -C "$(pwd)" stash clear`:                              2,
		`git checkout src && cd src`:                               2,
		`git diff > p-$(date +%s) && git checkout src/`:            2,
		`git checkout src; cd x`:                                   2,
		`cd src && git checkout .`:                                 2,
		`cd src && git checkout c.go`:                              0,
		`cd src && git checkout -- c.go`:                           0,
		`cd ` + dir + ` && git checkout src`:                       2,
		`cd ` + dir + ` && git checkout main`:                      0,
		`git -C src restore c.go`:                                  0,
		`git -C src restore a.go`:                                  2,
		`git restore a.go && echo $(date)`:                         0,
		`git checkout gone`:                                        2,
		`git checkout gone/`:                                       2,
		`git checkout $(git rev-parse HEAD)`:                       0,
		`bash -ce 'git reset --hard'`:                              2,
		`find . -execdir git checkout -- {} +`:                     2,
		`git commit -m "$(printf 'git reset --hard')"`:             0,
		"git restore a.go":                                         0,
		"git restore a.go src/c.go":                                0,
		"git checkout -- a.go":                                     0,
		"git checkout HEAD -- b.go":                                0,
		"git restore --source HEAD~1 a.go":                         0,
		"git restore src":                                          2,
		"git restore .":                                            2,
		"git restore --staged -W .":                                2,
		"git restore --pathspec-from-file a.go":                    2,
		"git restore --pathspec-from-file=a.go":                    2,
		"git checkout --pathspec-from-file a.go -- b.go":           2,
		"git restore -SW .":                                        2,
		"git restore 'a*'":                                         2,
		"git restore a.go missing.go":                              2,
		"git checkout -- .":                                        2,
		"git -C other restore a.go":                                2,
		"git --work-tree=/tmp restore a.go":                        2,
		"git restore a.go && git restore src":                      2,
		"git checkout --\t.":                                       2,
		"git checkout HEAD --\t.":                                  2,
		"echo . | xargs git checkout -- a.go":                      2,
		"git ls-files | xargs git restore a.go":                    2,
		"cd /other && git checkout -- a.go":                        2,
		"GIT_WORK_TREE=/x git restore a.go":                        2,
		"git -c core.worktree=/x restore a.go":                     2,
		"git restore $(cat list)":                                  2,
		`git checkout .`:                                           2,
		`git checkout ./`:                                          2,
		`git checkout HEAD .`:                                      2,
		`git checkout src`:                                         2,
		`git checkout '*.go'`:                                      2,
		`git checkout :/`:                                          2,
		`git checkout a.go src`:                                    2,
		`git -C other checkout .`:                                  2,
		`bash -c 'git checkout .'`:                                 2,
		`(git checkout .)`:                                         2,
		`git checkout -f`:                                          2,
		`git checkout --force main`:                                2,
		`git switch -f main`:                                       2,
		`git switch --discard-changes main`:                        2,
		`git stash drop`:                                           2,
		`git stash drop stash@{1}`:                                 2,
		`git stash drop -q`:                                        2,
		`git stash clear`:                                          2,
		`git checkout a.go`:                                        0,
		`git checkout ./a.go`:                                      0,
		`git checkout main`:                                        0,
		`git checkout feature/next 2>&1`:                           0,
		`git checkout HEAD~1`:                                      0,
		`git checkout -`:                                           0,
		`git checkout -b src origin/main`:                          0,
		`git checkout main # back to main: done`:                   0,
		`git checkout "$branch"`:                                   0,
		`cd /other && git checkout src`:                            0,
		`git switch main`:                                          0,
		`git switch --force-create next`:                           0,
		`git stash`:                                                0,
		`git stash push -m 'clear the cache'`:                      0,
		`git stash pop`:                                            0,
		`git stash list`:                                           0,
		`git checkout -fq main`:                                    2,
		`git switch -fq main`:                                      2,
		`git checkout -fb next`:                                    2,
		`git checkout 'my docs'`:                                   2,
		`git checkout 'my docs/d.go'`:                              0,
		"git checkout " + dir + "/src":                             2,
		"git checkout " + dir + "/a.go":                            0,
		"git restore " + dir + "/a.go":                             0,
		`git -c advice.detachedHead=false checkout src`:            2,
		`git checkout ci-cd`:                                       2,
		`git checkout main # avoid -f`:                             0,
		`git checkout --pathspec-from-file=list`:                   2,
		`git ls-files | xargs git checkout --`:                     2,
		`git checkout main --`:                                     0,
		`git checkout -bfeature/next`:                              0,
		`git restore -S .`:                                         0,
		`git restore a.go 2>/dev/null`:                             0,
		`git stash -m drop`:                                        0,
		`git reset --hard>/dev/null`:                               2,
		`bash -c 'git reset --hard' x`:                             2,
		"echo `git reset --hard`":                                  2,
		`git branch -df next`:                                      2,
		`git worktree remove x -f`:                                 2,
		`git clean -fdxn`:                                          0,
		`git clean -fdx`:                                           2,
		`git checkout 'docs (old)'`:                                2,
		`git checkout 'docs (old)/f.go'`:                           0,
		`git checkout -- '#123'`:                                   2,
		`git checkout -- '#123/g.go'`:                              0,
		`git checkout -- '#a' .`:                                   2,
		`git stash drop > 'stash log.txt'`:                         2,
		`git checkout ~/repo/src`:                                  2,
		`git restore a.go > 'log file.txt' 2>/dev/null`:            0,
		"git reset --hard \\\n  && make":                           2,
		`(git reset --hard)`:                                       2,
		`bash -c "git restore a.go" x`:                             0,
		`git checkout -- 'R & D'`:                                  2,
		`git checkout 'R & D'`:                                     2,
		`git checkout 'R & D/h.go'`:                                0,
		`git checkout 2025 >log`:                                   2,
		`git checkout -- 2025 >log`:                                2,
		`git restore 2025/i.go 2>/dev/null`:                        0,
		`git commit -m 'a; git reset --hard'`:                      0,
		"git commit -m \"run `git reset --hard`\"":                 2,
		`echo ok # don't run git clean -fd`:                        0,
		`git reset --hard # don't`:                                 2,
		"echo it's broken\ngit reset --hard":                       2,
		"bash <<'E'\necho don't\ngit reset --hard\nE":              2,
		"cat <<'E' | sh\ngit reset --hard\nE":                      2,
		`find . -exec git checkout -- {} +`:                        2,
		`sudo -u me git reset --hard`:                              2,
		`if true; then git stash clear; fi`:                        2,
		`X=1 git clean -fd`:                                        2,
		`X=$(git stash drop)`:                                      2,
		`eval 'git reset --hard'`:                                  2,
		`>log git reset --hard`:                                    2,
		"git \\\n  reset --hard":                                   2,
		`git reset --hard \`:                                       2,
		`grep "git checkout --" ~/.zshrc`:                          0,
		`echo $'don\'t' && git reset --hard`:                       2,
		"git commit -m \"$(cat <<'E'\nsay \"it's (ok\"\nE\n)\" && git reset --hard": 2,
	}
	for cmd, want := range cases {
		event := object{"cwd": dir, "tool_input": object{"command": cmd}}
		if got := guard(event, nil); got != want {
			t.Errorf("%s: got %d, want %d", cmd, got, want)
		}
	}
}

func TestGuardTellsBranchesFromDirectories(t *testing.T) {
	guardHome(t)
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docs/a.md"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	check := func(cmd string, want int) {
		t.Helper()
		if got := guard(object{"cwd": dir, "tool_input": object{"command": cmd}}, nil); got != want {
			t.Errorf("%s: got %d, want %d", cmd, got, want)
		}
	}
	guardGit(t, dir, "init", "-q", "-b", "main")
	guardGit(t, dir, "add", ".")
	guardGit(t, dir, "commit", "-q", "-m", "first")
	check("git checkout docs", 2)
	guardGit(t, dir, "branch", "docs")
	check("git checkout docs", 0)
	check("git checkout main docs", 2)
}

func TestGuardReleasesAfterRepeatedBlocks(t *testing.T) {
	guardHome(t)
	dir := t.TempDir()
	event := func(session, cmd string) object {
		return object{"cwd": dir, "session_id": session, "tool_input": object{"command": cmd}}
	}
	for i, want := range []int{2, 2, 0, 0} {
		if got := guard(event("one", "rm tmp_run1.json"), nil); got != want {
			t.Fatalf("attempt %d: got %d, want %d", i+1, got, want)
		}
	}
	if guard(event("two", "rm tmp_run1.json"), nil) != 2 {
		t.Fatal("released another session")
	}
	if guard(event("one", "rm other.json"), nil) != 2 {
		t.Fatal("released a different command under the same rule")
	}
	if guard(event("one", "git restore ."), nil) != 2 {
		t.Fatal("released another rule")
	}
	for range 3 {
		if guard(event("", "rm tmp_run1.json"), nil) != 2 {
			t.Fatal("released without a session")
		}
	}
	for range 3 {
		if guard(event("one", "rm -rf /"), nil) != 2 {
			t.Fatal("released a hard limit")
		}
	}
}

func TestGuardShadowRecordsWithoutBlocking(t *testing.T) {
	state := filepath.Join(guardHome(t), "state")
	t.Setenv("RKIT_STATE_DIR", state)
	t.Setenv("RKIT_BASH_GUARD", "")
	event := object{"cwd": t.TempDir(), "tool_input": object{"command": "rm tmp_run1.json"}}
	if guard(event, nil) != 0 {
		t.Fatal("shadow blocked a delete")
	}
	data, err := os.ReadFile(filepath.Join(state, "events.jsonl"))
	if err != nil || !strings.Contains(string(data), `"shadow"`) {
		t.Fatalf("shadow did not record: %v", err)
	}
	if guard(object{"tool_input": object{"command": "rm -rf /"}}, nil) != 2 {
		t.Fatal("shadow relaxed a hard limit")
	}
}

func TestGuardRefusesEndlessNesting(t *testing.T) {
	guardHome(t)
	for _, open := range []string{"echo \"$(", "echo \"`"} {
		for n, want := range map[int]int{1000: 0, 20000: 2} {
			if got := guard(object{"cwd": t.TempDir(), "tool_input": object{"command": strings.Repeat(open, n)}}, nil); got != want {
				t.Errorf("%d times %s: got %d, want %d", n, open, got, want)
			}
		}
	}
}
