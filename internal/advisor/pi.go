package advisor

import (
	"errors"
	"rkit/internal/agent"
	"rkit/internal/core"
	"strings"
)

func init() { advisors.Register(agent.Pi, Question.pi) }

func (q Question) pi() (string, string, error) {
	args, err := agent.PiBatch(q.Model, q.Effort)
	if err != nil {
		return "", "", err
	}
	id := q.Session
	if id == "" {
		id, err = core.UUID()
		if err != nil {
			return "", "", err
		}
		id = id[:8] + "-" + id[8:12] + "-" + id[12:16] + "-" + id[16:20] + "-" + id[20:]
		args = append(args, "--session-id", id)
	} else {
		args = append(args, "--session", id)
	}
	out, err := q.invoke(args, q.Prompt+"\n\nNo tools are available. Answer from the supplied context only.\n"+q.Message)
	if err != nil {
		return "", "", err
	}
	reply := strings.TrimSpace(string(out))
	if reply == "" {
		return "", "", errors.New("Empty Pi advisor response")
	}
	return id, reply, nil
}
