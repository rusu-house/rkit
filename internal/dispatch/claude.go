package dispatch

import (
	"errors"
	"fmt"
	"rkit/internal/agent"
	"rkit/internal/core"
	"rkit/internal/worker"
)

const channelFlag = "--claude-channel"

func init() {
	hosts.Register(agent.Claude, host{
		reviewerPrompt: true,
		notify: func(dir, assignment, session, prompt string) object {
			if worker.Send(dir, assignment, session, prompt) != nil {
				return pending("Cannot notify the local Claude Code channel")
			}
			return object{"state": "sent"}
		},
	})
}

func (r request) applyOverrides(chosen object, existing bool) error {
	kind := core.Str(chosen["kind"])
	key := agent.Lookup(kind).ChannelKey
	if r.Has(channelFlag) {
		if kind != agent.Claude {
			return errors.New("--claude-channel requires a Claude Code worker")
		}
		if existing && !core.Truth(chosen[key]) {
			return errors.New("Set the Claude Code channel when starting a new worker")
		}
		chosen[key] = true
	}
	if r.settings != "" {
		if kind != agent.Claude {
			return fmt.Errorf("--settings requires a Claude worker. Selected worker: %s", kind)
		}
		chosen["settings"] = r.settings
	}
	return nil
}
