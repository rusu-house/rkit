package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"rkit/internal/adapter"
	"rkit/internal/core"
	"runtime"
	"strings"
)

func init() { advisors.Register(adapter.Codex, Question.codex) }

func ToolchainAccess() []string {
	var paths []string
	if runtime.GOOS == "darwin" {
		for _, p := range []string{"/Library/Developer/CommandLineTools", "/opt/homebrew/bin", "/opt/homebrew/opt", "/opt/homebrew/Cellar"} {
			if fi, err := os.Stat(p); err == nil && fi.IsDir() {
				paths = append(paths, fmt.Sprintf("%q = \"read\"", p))
			}
		}
	}
	return paths
}
func (q Question) codex() (string, string, error) {
	reply := filepath.Join(q.Dir, "last-reply.txt")
	if err := os.Remove(reply); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", "", err
	}
	session := q.Session
	argv := []string{"exec"}
	if session != "" {
		argv = append(argv, "resume")
	} else if q.Prompt != "" {
		instructions, err := core.EncodeJSON(q.Prompt, false)
		if err != nil {
			return "", "", err
		}
		argv = append(argv, "-c", "developer_instructions="+strings.TrimSpace(string(instructions)))
	}
	root, _ := core.EncodeJSON(q.Cwd, false)
	path := strings.TrimSpace(string(root))
	access := append([]string{"\":minimal\" = \"read\"", path + " = \"read\""}, ToolchainAccess()...)
	argv = append(argv, "-c", "projects={ "+path+" = { trust_level = \"untrusted\" } }", "-c", "default_permissions=\"rkit-advisor\"", "-c", "permissions.rkit-advisor.filesystem={ "+strings.Join(access, ", ")+" }", "-c", "permissions.rkit-advisor.network.enabled=false", "--skip-git-repo-check", "--json", "-o", reply)
	if q.Model != "" {
		argv = append(argv, "-m", q.Model)
	}
	if q.Effort != "" {
		argv = append(argv, "-c", "model_reasoning_effort="+q.Effort)
	}
	if session != "" {
		argv = append(argv, session)
	}
	out, err := q.invoke(append(argv, "-"), q.Message)
	if err != nil {
		return "", "", err
	}
	data, err := os.ReadFile(reply)
	if err != nil || strings.TrimSpace(string(data)) == "" {
		return "", "", errors.New("exit status: 0")
	}
	if session == "" {
		for _, line := range bytes.Split(out, []byte{'\n'}) {
			var event map[string]any
			if json.Unmarshal(line, &event) == nil && event["type"] == "thread.started" {
				session, _ = event["thread_id"].(string)
				break
			}
		}
		if session == "" {
			return "", "", errors.New("Advisor returned no thread ID")
		}
	}
	return session, strings.TrimSpace(string(data)), nil
}
