//go:build rkit_test

package advisor

import (
	"errors"
	"rkit/internal/agent"
	"strings"
)

func init() {
	advisors.Register(agent.Fake, func(q Question) (string, string, error) {
		args := []string{"ask"}
		if q.Model != "" {
			args = append(args, "--model", q.Model)
		}
		out, err := q.invoke(args, q.Prompt+"\n\n"+q.Message)
		text := strings.TrimSpace(string(out))
		if err == nil && text == "" {
			err = errors.New("exit status: 0")
		}
		return "", text, err
	})
}
