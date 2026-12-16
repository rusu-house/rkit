package workertools

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// No network, Docker daemon or account is needed for these protocol tests.
func TestRepositoryReads(t *testing.T) {
	for _, v := range []struct{ asked, want string }{
		{"pr view 12 --json title -c", "pr view --repo github.com/acme/widgets 12 --json title -c"},
		{"run list --limit=5", "run list --repo github.com/acme/widgets --limit 5"},
		{"api /repos/Acme/widgets/pulls?state=open", "api --hostname github.com --method GET /repos/Acme/widgets/pulls?state=open"},
	} {
		got, err := ghArgs("acme/widgets", strings.Fields(v.asked))
		if err != nil || !slices.Equal(got, strings.Fields(v.want)) {
			t.Errorf("%s: %v %v", v.asked, got, err)
		}
	}
	for _, args := range [][]string{
		{"pr", "merge", "3"}, {"pr", "view", "--repo", "other/repo"}, {"issue", "list", "--author", "a\" repo:elsewhere \""},
		{"run", "view", "12", "--attempt", "1/.."}, {"run", "list", "--created", "today&branch=x"},
		{"api", "repos/acme/widgetſ"}, {"api", "repos/acme/widgets/forks"}, {"api", "repos/acme/widgets", "--method=POST"},
		{"api", "repos/acme/widgets/%2e%2e/user"}, {"api", "repos/acme/widgets", "-H", "Accept: text/plain\nX-Test: 1"},
	} {
		if _, err := ghArgs("acme/widgets", args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

func TestGeneratedSettings(t *testing.T) {
	dirs := []string{"/tools/*/archives"}
	scope := object{
		"permissions": object{"allow": []string{"Edit(//cache/[a-z]/**)"}},
		"sandbox":     object{"filesystem": object{"allowWrite": dirs}},
	}
	if reach := opened(scope, "/"); !slices.Equal(reach, []string{"/tools", "/cache"}) {
		t.Fatal(reach)
	}
	if dirs[0] != "/tools/*/archives" {
		t.Fatal("scope changed during host tool selection")
	}
}

func TestSettingsAndReplacedBinaries(t *testing.T) {
	root := t.TempDir()
	real := canonical("/bin/echo")
	if real == "" {
		t.Fatal("missing echo")
	}
	args := []string{"--repo", "acme/widgets", "--gh", real, "--project", root}
	if err := os.Mkdir(filepath.Join(root, ".claude"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, ".claude", "settings.local.json")
	if err := os.WriteFile(path, []byte(`{"permissions":{"allow":["Edit(//usr/**)","Edit(//bin/**)"]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	var warnings bytes.Buffer
	if o, err := parseTools(args, &warnings); err != nil || o.gh != "" || !strings.Contains(warnings.String(), "gh_read is withheld") {
		t.Fatalf("%v %v %s", o, err, warnings.String())
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := parseTools(args, io.Discard); err == nil {
		t.Fatal("accepted unreadable settings")
	}
	link := filepath.Join(root, "gh")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if o, err := parseTools([]string{"--repo", "acme/widgets", "--gh", link}, io.Discard); err != nil || o.gh != "" {
		t.Fatalf("replaced gh: %v %v", o, err)
	}
}
func TestToolsSession(t *testing.T) {
	var out bytes.Buffer
	o := offer{repo: "acme/widgets", gh: "/bin/echo"}
	input := `bad
{"method":"notifications/initialized"}
{"method":"ping","id":1}
{"method":"tools/call","id":2,"params":{"name":"gh_read","arguments":{"args":["issue","view","2"]}}}
{"method":"tools/call","id":3,"params":{"name":"container_run"}}`
	if err := o.serve(strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	want := `{"id":1,"jsonrpc":"2.0","result":{}}
{"id":2,"jsonrpc":"2.0","result":{"content":[{"text":"issue view --repo github.com/acme/widgets 2\n","type":"text"}],"isError":false}}
{"error":{"code":-32602,"message":"Unknown tool"},"id":3,"jsonrpc":"2.0"}
`
	if out.String() != want {
		t.Fatal(out.String())
	}
}
func TestArchiveAndIsolation(t *testing.T) {
	root := canonical(t.TempDir())
	file := filepath.Join(root, "tree.tar")
	if err := os.WriteFile(file, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := packed(root, file)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	hidden := filepath.Join(root, ".hidden.tar")
	if err := os.WriteFile(hidden, nil, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "symlink.tar")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	hard := filepath.Join(root, "hard.tar")
	if err := os.Link(file, hard); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{hidden, link, hard, file} {
		if f, err := packed(root, name); err == nil {
			f.Close()
			t.Fatalf("accepted %s", name)
		}
	}
	o := offer{cache: "/cache"}
	args := o.create(request{image: "local", seconds: 300}, "test")
	for _, flag := range []string{"--pull=never", "--network=none", "--cap-drop=ALL", "--user=65534:65534", "--security-opt=no-new-privileges", "--env=HTTPS_PROXY=", "--mount=type=bind,src=/cache,dst=/deps/go-mod,readonly"} {
		if !slices.Contains(args, flag) {
			t.Errorf("missing %s", flag)
		}
	}
	if _, err := parseRequest(object{"image": "--privileged", "archive": file, "command": []any{"true"}}); err == nil {
		t.Fatal("image accepted a flag")
	}
}
