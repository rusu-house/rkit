// Package agent describes the CLIs compiled into this binary. Config files
// select an ID, never a command or a permission policy.
package agent

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

// CLI contains only facts shared by more than one service. Installers,
// hook handlers and permission policies stay in the packages that own them.
type CLI struct {
	enabled                   func() bool
	ID, Program, Herdr        string
	SessionEnv, Resume, Ready string
	options                   func(Launch) []string
	ShortModel                bool
	SupportsEffortOff         bool
	PaneArgs                  func() []string
	ChannelKey                string
	SandboxEnv                string
	Title                     string
	ProjectEnv                string
	StopCheckBudget           time.Duration
	Learnings                 func(home string) string
}

type Launch struct {
	Model, Effort, Session string
	Local                  bool
	Args                   []string
}

// Launch places the native resume command between the agent's options and
// the caller's arguments. User input after -- must stay at the end.
func (c CLI) Launch(l Launch) []string {
	args := c.options(l)
	if l.Session != "" && c.Resume != "" {
		args = append(args, c.Resume, l.Session)
	}
	return append(args, l.Args...)
}

func (l Launch) flags() []string {
	if i := slices.Index(l.Args, "--"); i >= 0 {
		return l.Args[:i]
	}
	return l.Args
}

func (l Launch) modelArgs() []string {
	if l.Model == "" {
		return nil
	}
	return []string{"--model", l.Model}
}

var clis []CLI

func register(p CLI) {
	if p.ID == "" || p.Program == "" || p.options == nil {
		panic("incomplete adapter")
	}
	for _, old := range clis {
		if old.ID == p.ID {
			panic("duplicate adapter: " + p.ID)
		}
	}
	clis = append(clis, p)
	slices.SortFunc(clis, func(a, b CLI) int { return strings.Compare(a.ID, b.ID) })
}

// BuiltIn returns the stable order for install --agent all. Test adapters
// must always be selected explicitly.
func BuiltIn() []string { return names(false) }
func Names() []string   { return names(true) }

func names(explicit bool) []string {
	ids := make([]string, 0, len(clis))
	for _, p := range clis {
		if p.enabled == nil || explicit && p.enabled() {
			ids = append(ids, p.ID)
		}
	}
	return ids
}

// Lookup returns a zero value for unavailable adapters. Callers that perform
// actions must require an explicit binding before acting.
func Lookup(id string) CLI {
	for _, p := range clis {
		if p.ID == id && (p.enabled == nil || p.enabled()) {
			return p
		}
	}
	return CLI{}
}

func SessionKeys() []string {
	return envKeys(func(c CLI) string { return c.SessionEnv })
}

func SandboxKeys() []string {
	return envKeys(func(c CLI) string { return c.SandboxEnv })
}

func envKeys(key func(CLI) string) []string {
	var keys []string
	for _, c := range clis {
		if name := key(c); name != "" {
			keys = append(keys, name)
		}
	}
	return keys
}

func Sessions() []string {
	var ids []string
	for _, key := range SessionKeys() {
		if id := os.Getenv(key); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// Bindings are populated by each service's adapter files at package init.
// Unknown and disabled agents never inherit another adapter's handler.
type Bindings[T any] map[string]T

func (b Bindings[T]) Register(id string, handler T) {
	if _, ok := b[id]; ok || id == "" {
		panic("duplicate or empty adapter: " + id)
	}
	b[id] = handler
}

func (b Bindings[T]) Require(id string) (T, error) {
	if h, ok := b[id]; ok && Lookup(id).ID != "" {
		return h, nil
	}
	var zero T
	return zero, fmt.Errorf("Agent '%s' does not support this operation", id)
}

// HookHost names the agent that called this hook. Most hosts call hooks
// directly. A bridge passes the agent ID explicitly instead.
func HookHost() CLI {
	if id := os.Getenv("RKIT_HOOK_AGENT"); id != "" {
		return Lookup(id)
	}
	return Lookup(Default())
}

func ProjectDir() string {
	if path := os.Getenv("RKIT_PROJECT_DIR"); path != "" {
		return path
	}
	if key := HookHost().ProjectEnv; key != "" {
		return os.Getenv(key)
	}
	return ""
}
