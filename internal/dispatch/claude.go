package dispatch

import (
	"ai-harness/internal/adapter"
	"ai-harness/internal/agents"
	"errors"
	"fmt"
	"strings"
)

const channelFlag = "--claude-channel"

func init() {
	hosts.Register(adapter.Claude, host{
		reviewerPrompt: true,
		ciPrompt: func(exe string, native bool, _ *strings.Replacer) (string, error) {
			if native {
				return "", nil
			}
			return "\nFor unreplied review threads, use `" + exe + " pr threads <url> --unreplied`.", nil
		},
		notify: func(dir, assignment, session, prompt string) object {
			if agents.Send(dir, assignment, session, prompt) != nil {
				return pending("Cannot notify the local Claude Code channel")
			}
			return object{"state": "sent"}
		},
	})
}

func (r request) applyOverrides(chosen object, existing bool) error {
	kind := str(chosen["kind"])
	key := adapter.Lookup(kind).ChannelKey
	if r.Has(channelFlag) {
		if kind != adapter.Claude {
			return errors.New("--claude-channel requires a Claude Code worker")
		}
		if existing && !truth(chosen[key]) {
			return errors.New("Set the Claude Code channel when starting a new worker")
		}
		chosen[key] = true
	}
	if r.settings != "" {
		if kind != adapter.Claude {
			return fmt.Errorf("--settings requires a Claude worker. Selected worker: %s", kind)
		}
		chosen["settings"] = r.settings
	}
	return nil
}
