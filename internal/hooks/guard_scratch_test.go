package hooks

import "testing"

func TestGuardScratchDeletes(t *testing.T) {
	guardHome(t)
	t.Setenv("GUARD_SET", "src")
	const pad = "/private/tmp/claude-501/-work-demo/1b2c-3d/scratchpad"
	cases := map[string]int{
		"D=$(mktemp -d); make seed; rm -rf $D":                    0,
		"D=$(mktemp -d)\nrm -rf \"$D\"\necho ok":                  0,
		"D=$(mktemp -d) && rm -rf \"${D}\" 2>/dev/null":           0,
		"D=$(mktemp -d); trap 'rm -rf \"$D\"' EXIT; ls":           0,
		"A=$(mktemp); B=$(mktemp -d); rm -rf $A $B":               0,
		"rm -rf " + pad + "/clone":                                0,
		"rm -f " + pad + "/a.txt " + pad + "/out/b.txt; ls":       0,
		"rm -rf \"" + pad + "/clone\"":                            0,
		"rm -rf " + pad + "/.cache":                               0,
		"D=\"$(mktemp -d)\" || exit 1\nls\nrm -rf $D":             0,
		"export D=$(mktemp -d); rm -rf $D; echo done":             0,
		"A=$(mktemp); B=$(mktemp); rm $A; rm $B":                  0,
		"GUARD_SET=$(mktemp -d) make test; rm -rf \"$GUARD_SET\"": 2,
		"GUARD_SET=$(mktemp -d); rm -rf $GUARD_SET":               2,
		"D=$(mktemp -d) make test; rm -rf $D":                     2,
		"D=$(mktemp -d)/src; rm -rf \"$D\"":                       2,
		"D=\"$(mktemp -d)/src\"; rm -rf \"$D\"":                   2,
		"D=$(mktemp -d) & rm -rf $D":                              2,
		"rm -rf $D; D=$(mktemp -d)":                               2,
		"echo \"D=$(mktemp -d)\"; rm -rf $D":                      2,
		"(D=$(mktemp -d); ls); rm -rf $D":                         2,
		"D=$(mktemp -d); find src | xargs rm -f $D":               2,
		"rm -rf " + pad + "/..":                                   2,
		"rm -rf " + pad + "/a/.":                                  2,
		"rm -rf $D":                                               2,
		"D=$(mktemp -d); D=src; rm -rf $D":                        2,
		"D=$(mktemp -d); read -r D; rm -rf $D":                    2,
		"D=$(mktemp -d); for D in src docs; do rm -rf $D; done":   2,
		"D=$(mktemp -d); rm -rf $D src":                           2,
		"D=$(mktemp -d); rm -rf $D 2>/dev/null src":               2,
		"D=$(mktemp -d); rm -rf $D; rm -rf src":                   2,
		"D=$(mktemp -d); rm -rf $D/../src":                        2,
		"D=$(mktemp -d); rm -rf $D/":                              2,
		"D=$(mktemp -d); rm -rf $DIR":                             2,
		"D=$(mktemp -d); rm -rf \"$D\"'/../src'":                  2,
		"D=$(mktemp -d); rm -rf $D \\\n src":                      2,
		"rm -rf " + pad:                                           2,
		"rm -rf " + pad + "/":                                     2,
		"rm -rf " + pad + "/*":                                    2,
		"rm -rf " + pad + "/../../other":                          2,
		"rm -rf " + pad + "/a/../../../other":                     2,
		"rm -rf /tmp/build-cache":                                 2,
	}
	for cmd, want := range cases {
		if got := guard(object{"session_id": cmd, "cwd": t.TempDir(), "tool_input": object{"command": cmd}}, nil); got != want {
			t.Errorf("%q: %d, want %d", cmd, got, want)
		}
	}
}
