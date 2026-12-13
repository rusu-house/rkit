package check

import (
	"bytes"
	"maps"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"ai-harness/internal/core"
)

func TestHookOrderAndSessionFlag(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, manifestPath)
	write(t, path, `{"hooks":{
		"SessionStart":null,
		"Stop":[{"hooks":[{"command":"bin resume-runs --session-start"}]}],
		"SessionStart":[{"hooks":[
			{"command":"bin resume-runs --session-start"},
			{"command":"bin resume-runs"},
			{"command":"bin other --session-start"}]},
			{"matcher":null,"hooks":[{"command":"bin resume-runs"}]}]
	}}`)
	hooks, err := readHooks(path)
	want := []hook{
		{"SessionStart", "bin resume-runs", ""},
		{"SessionStart", "bin resume-runs", ""},
		{"SessionStart", "bin other --session-start", ""},
		{"SessionStart", "bin resume-runs", nil},
		{"Stop", "bin resume-runs --session-start", ""},
	}
	if err != nil || !reflect.DeepEqual(hooks, want) {
		t.Fatalf("hooks = %#v, err = %v", hooks, err)
	}
	rows, err := hookRows(root)
	if err != nil || !reflect.DeepEqual(rows["resume-runs"], []binding{{"SessionStart", ""}, {"SessionStart", nil}}) {
		t.Fatalf("rows = %#v, err = %v", rows, err)
	}
}

func TestInvalidHooks(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, manifestPath)
	for _, value := range []string{"null", "[]", `{"Stop":false}`, `{"Stop":[{"hooks":[{}]}]}`, `{"Stop":[{"hooks":[{"command":1}]}]}`} {
		write(t, path, `{"hooks":`+value+`}`)
		if _, err := hookRows(root); err == nil {
			t.Errorf("accepted %s", value)
		}
	}
}

func TestCatalogTrackingAndEscapes(t *testing.T) {
	root := fixture(t)
	write(t, filepath.Join(root, manifestPath), `{"hooks":{"Stop":[{"matcher":"a|b","hooks":[{"command":"bin stop-verify"}]}]}}`)
	agent := filepath.Join(root, "shared/agents/sample.md")
	write(t, agent, "---\nname: sample\ndescription: ok\nmodel: small\n---\n")
	write(t, filepath.Join(root, "shared/skills/example/SKILL.md"), "---\r\nname: example\r\n# note: comment\r\ndescription: \"x | y: z\"\r\ndisable-model-invocation: TRUE\r\n---\n")
	if _, err := git(root, nil, "add", "--", "shared"); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "shared/agents/extra.md"), "---\nname: untracked\n---")
	got, err := generateCatalog(root)
	if err != nil || !strings.Contains(got, `| example | 手動 | x \| y: z |`) || !strings.Contains(got, `| stop-verify | Stop:a\|b |`) || strings.Contains(got, "untracked") {
		t.Fatalf("%v\n%s", err, got)
	}
	var out bytes.Buffer
	if Run(root, []string{"catalog", "--check"}, &out, &out) != 0 || out.Len() != 0 {
		t.Fatal(out.String())
	}
	for _, bad := range []string{"name: a\nname: sample\ndescription: ok\nmodel: small", "name: different\ndescription: ok\nmodel: small", "name: sample\nmodel: small", "name: sample\ndescription: ok"} {
		write(t, agent, "---\n"+bad+"\n---\n")
		out.Reset()
		if Run(root, []string{"catalog", "--check"}, &out, &out) != 1 || !strings.Contains(out.String(), "shared/agents/sample.md") {
			t.Fatalf("accepted %q: %s", bad, out.String())
		}
	}
}

func TestEnvCalls(t *testing.T) {
	files := []source{
		{"internal/x/x.go", []string{
			"package x", `import env "os"`,
			`func Read(fallback, key string) string { return env.Getenv(key) }`,
			`func private(key string) { env.LookupEnv(key) }`,
		}},
		{"internal/y/y.go", []string{
			"package y", `import ( x "ai-harness/internal/x"; "os" )`,
			`func private(string) {}`,
			`func f() {`,
			` x.Read("FALLBACK", "LIMIT")`,
			` private("IGNORE") // os.Getenv("COMMENT")`,
			` matches := func(key, value string) bool {`,
			`   return os.Getenv(key) == value`,
			` }`,
			` matches("WORKER", "VALUE")`,
			` os.LookupEnv("LIMIT")`,
			` os.Getenv("DIRECT")`,
			`}`,
		}},
	}
	got, err := envReads(files)
	want := map[string]string{"LIMIT": "internal/y/y.go:5", "WORKER": "internal/y/y.go:10", "DIRECT": "internal/y/y.go:12"}
	if err != nil || !maps.Equal(got, want) {
		t.Fatalf("reads = %v, err = %v", got, err)
	}
}

func TestAgentExceptions(t *testing.T) {
	if len(hits("mycodex Claudette fabled chatgpt CHATGPT")) != 0 || len(hits("isClaudeReady useOpenAI CODEX_1 opus")) != 4 {
		t.Fatal("product name boundaries")
	}
	for _, item := range agentExceptions() {
		if !agentSource(item.path) || item.why == "" {
			t.Errorf("invalid exception: %+v", item)
		}
	}
	var out bytes.Buffer
	r := runner{out: &out}
	allowed := []agentException{{"x.go", "isClaudeReady", "test"}}
	for _, file := range []source{
		{"x.go", []string{"isClaudeReady() && useCodex()"}},
		{"y.go", []string{"isClaudeReady()"}},
		{"x.go", []string{"renamed()"}},
	} {
		if r.checkAgents([]source{file}, allowed) {
			t.Error(file)
		}
	}
}

func TestInstalledBinDrift(t *testing.T) {
	root := fixture(t)
	for _, item := range binSpellings() {
		write(t, filepath.Join(root, item.path), item.text)
	}
	var out bytes.Buffer
	r := runner{root: root, out: &out}
	if result, err := r.binPaths(); err != nil || result != pass {
		t.Fatalf("%v\n%s", err, &out)
	}
	write(t, filepath.Join(root, "harness"), "wrong")
	write(t, filepath.Join(root, "extra.sh"), core.InstalledBin("$HOME"))
	if _, err := git(root, nil, "add", "--", "extra.sh"); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "new.go"), core.InstalledBin("~"))
	write(t, filepath.Join(root, "new_test.go"), core.InstalledBin("~"))
	out.Reset()
	if result, err := r.binPaths(); err != nil || result != fail {
		t.Fatalf("%v\n%s", err, &out)
	}
	for _, file := range []string{"harness", "extra.sh", "new.go"} {
		if !strings.Contains(out.String(), file+":") {
			t.Errorf("missed drift in %s\n%s", file, &out)
		}
	}
	if strings.Contains(out.String(), "new_test.go") {
		t.Error(&out)
	}
}
