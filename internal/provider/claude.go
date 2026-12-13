package provider

import (
	"ai-harness/internal/adapter"
	"ai-harness/internal/core"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func init() { advisors.Register(adapter.Claude, Question.claude) }

func (q Question) claude() (string, string, error) {
	argv := []string{"-p", "--permission-mode", "dontAsk", "--strict-mcp-config", "--setting-sources", "user", "--tools", "Read,Grep,Glob", "--output-format", "json"}
	if q.Model != "" {
		argv = append(argv, "--model", q.Model)
	}
	if q.Effort != "" {
		argv = append(argv, "--effort", q.Effort)
	}
	session, flag := q.Session, "--resume"
	if session == "" {
		id, err := core.UUID()
		if err != nil {
			return "", "", err
		}
		session = fmt.Sprintf("%s-%s-%s-%s-%s", id[:8], id[8:12], id[12:16], id[16:20], id[20:])
		flag = "--session-id"
	}
	out, err := q.invoke(append(argv, flag, session, "--append-system-prompt", q.Prompt), q.Message)
	var response struct {
		Result  string
		IsError any `json:"is_error"`
	}
	if json.Unmarshal(out, &response) == nil && strings.TrimSpace(response.Result) != "" {
		text := strings.TrimSpace(response.Result)
		if response.IsError != nil && response.IsError != false {
			return "", "", errors.New(text)
		}
		return session, text, nil
	}
	if err == nil {
		err = errors.New("exit status: 0")
	}
	return "", "", err
}
