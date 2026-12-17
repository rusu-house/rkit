package hooks

import (
	"os"
	"path/filepath"
	"testing"
)

func scratchDir(t *testing.T) string {
	root, err := os.MkdirTemp("/tmp", "claude-0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	pad := filepath.Join(root, "project/session/scratchpad")
	if err := os.MkdirAll(filepath.Join(pad, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	return pad
}

func TestGuardScratchDeletes(t *testing.T) {
	guardHome(t)
	t.Setenv("GUARD_SET", "src")
	pad := scratchDir(t)
	cases := map[string]int{
		"D=$(mktemp -d); make seed; rm -rf $D":                                               0,
		"D=$(mktemp -d)\nrm -rf \"$D\"\necho ok":                                             0,
		"D=$(mktemp -d) && rm -rf \"${D}\" 2>/dev/null":                                      0,
		"D=$(mktemp -d); trap 'rm -rf \"$D\"' EXIT; ls":                                      0,
		"A=$(mktemp); B=$(mktemp -d); rm -rf $A $B":                                          0,
		"rm -rf " + pad + "/clone":                                                           0,
		"rm -f " + pad + "/a.txt " + pad + "/out/b.txt; ls":                                  0,
		"rm -rf \"" + pad + "/clone\"":                                                       0,
		"rm -rf " + pad + "/.cache":                                                          0,
		"D=\"$(mktemp -d)\" || exit 1\nls\nrm -rf $D":                                        0,
		"export D=$(mktemp -d); rm -rf $D; echo done":                                        0,
		"A=$(mktemp); B=$(mktemp); rm $A; rm $B":                                             0,
		"GUARD_SET=$(mktemp -d) make test; rm -rf \"$GUARD_SET\"":                            2,
		"GUARD_SET=$(mktemp -d); rm -rf $GUARD_SET":                                          2,
		"D=$(mktemp -d) make test; rm -rf $D":                                                2,
		"D=$(mktemp -d)/src; rm -rf \"$D\"":                                                  2,
		"D=\"$(mktemp -d)/src\"; rm -rf \"$D\"":                                              2,
		"D=$(mktemp -d) & rm -rf $D":                                                         2,
		"rm -rf $D; D=$(mktemp -d)":                                                          2,
		"echo \"D=$(mktemp -d)\"; rm -rf $D":                                                 2,
		"(D=$(mktemp -d); ls); rm -rf $D":                                                    2,
		"D=$(mktemp -d); find src | xargs rm -f $D":                                          2,
		"rm -rf " + pad + "/..":                                                              2,
		"rm -rf " + pad + "/a/.":                                                             2,
		"S=" + pad + "; rm -rf $S/base && mkdir -p $S/base":                                  0,
		"S=\"" + pad + "\"\nrm -f \"$S/a.txt\" ${S}/b.txt":                                   0,
		"T=" + pad + "/clone; rm -rf $T":                                                     0,
		"M=/work\nS=" + pad + "\nrm -rf $S/x":                                                2,
		"S=" + pad + " && rm -rf $S/x":                                                       0,
		"export S=" + pad + "; rm -rf $S/x":                                                  0,
		"S=" + pad + "; T=$S; bash -c 'set -e; rm -rf \"$T/base\"; echo done'":               2,
		"S=" + pad + "; bash -c 'set -e; rm -rf \"$S/base\"; echo done'":                     2,
		"SCRIPT='set -e; rm -rf \"$S/base\"; echo done'; S=" + pad + "; bash -c \"$SCRIPT\"": 2,
		"S=" + pad + "; SCRIPT='set -e; rm -rf \"$S/base\"; echo done'; bash -c \"$SCRIPT\"": 2,
		"S=" + pad + "; bash <<'E'\nrm -rf $S/base\nE":                                       2,
		"S=" + pad + "; T='$S/base'; rm -rf \"$T\"":                                          2,
		"S=" + pad + "; rm -rf '$S/x'":                                                       2,
		"D=$(mktemp -d); rm -rf $D/x":                                                        2,
		"S=" + pad + "; rm -rf $S/a $S/b; make":                                              0,
		"S=" + pad + "; make; rm -rf $S/x":                                                   2,
		"S=src; S=" + pad + "; rm -rf $S/x":                                                  2,
		"S='" + pad + "/x; '; rm -rf $S/base":                                                2,
		"export S=" + pad + " T=src; rm -rf $S/x":                                            2,
		"export UID=1 && S=" + pad + "; rm -rf $S/x":                                         2,
		"IFS=/; S=" + pad + "; rm -rf $S/x":                                                  2,
		"_=" + pad + "; rm -rf \"$_/x\"":                                                     2,
		"S='\"" + pad + "\"'; rm -rf \"$S/x\"":                                               2,
		"cd project && S=" + pad + "; rm -rf $S/x":                                           2,
		"test -d x && S=" + pad + "\nrm -rf $S/x":                                            2,
		"if false; then\nS=" + pad + "\nfi; rm -rf $S/x":                                     2,
		"S=" + pad + "; unset S; rm -rf $S/x":                                                2,
		"S=" + pad + "; rm -rf $S":                                                           2,
		"S=" + pad + "; rm -rf $S/*":                                                         2,
		"S=" + pad + "; rm -rf $S/../x":                                                      2,
		"S=" + pad + "; rm -rf $SRC/x":                                                       2,
		"S=" + pad + "; S=src; rm -rf $S/x":                                                  2,
		"S=" + pad + "/../../x; rm -rf $S/y":                                                 2,
		"rm -rf $S/x; S=" + pad:                                                              2,
		"S=" + pad + " make; rm -rf $S/x":                                                    2,
		"GUARD_SET=" + pad + "; rm -rf $GUARD_SET/x":                                         0,
		"S=" + pad + "; rm -rf $S/x src":                                                     2,
		"rm -rf '" + pad + "/clone'":                                                         0,
		"D=$(mktemp -d -t demo.XXXX); rm -rf $D":                                             0,
		"D=$(mktemp -d \"build cache.XXXX\"); rm -rf $D":                                     2,
		"D=$(mktemp -d); rm -rf $D' ' src":                                                   2,
		"rm -rf $D":                                                                          2,
		"D=$(mktemp -d); D=src; rm -rf $D":                                                   2,
		"D=$(mktemp -d); read -r D; rm -rf $D":                                               2,
		"D=$(mktemp -d); for D in src docs; do rm -rf $D; done":                              2,
		"D=$(mktemp -d); rm -rf $D src":                                                      2,
		"D=$(mktemp -d); rm -rf $D 2>/dev/null src":                                          2,
		"D=$(mktemp -d); rm -rf $D; rm -rf src":                                              2,
		"D=$(mktemp -d); rm -rf $D/../src":                                                   2,
		"D=$(mktemp -d); rm -rf $D/":                                                         2,
		"D=$(mktemp -d); rm -rf $DIR":                                                        2,
		"D=$(mktemp -d); rm -rf \"$D\"'/../src'":                                             2,
		"D=$(mktemp -d); rm -rf $D \\\n src":                                                 2,
		"rm -rf " + pad:                                                                      2,
		"rm -rf " + pad + "/":                                                                2,
		"rm -rf " + pad + "/*":                                                               2,
		"rm -rf " + pad + "/../../other":                                                     2,
		"rm -rf " + pad + "/a/../../../other":                                                2,
		"rm -rf /tmp/build-cache":                                                            2,
	}
	for cmd, want := range cases {
		if got := guard(object{"session_id": cmd, "cwd": t.TempDir(), "tool_input": object{"command": cmd}}, nil); got != want {
			t.Errorf("%q: %d, want %d", cmd, got, want)
		}
	}
}

func TestGuardScratchDeleteThroughLink(t *testing.T) {
	guardHome(t)
	pad := scratchDir(t)
	if err := os.Symlink(t.TempDir(), filepath.Join(pad, "linked")); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{"out/a": 0, "linked": 0, "linked/.git": 2, "new/.git": 2} {
		cmd := "ln -s \"$PWD\" " + pad + "/new && rm -rf " + filepath.Join(pad, path)
		if got := guard(object{"session_id": path, "cwd": t.TempDir(), "tool_input": object{"command": cmd}}, nil); got != want {
			t.Errorf("%s: %d, want %d", path, got, want)
		}
	}
}
