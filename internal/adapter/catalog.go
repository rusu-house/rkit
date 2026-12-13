// Package adapter describes the CLIs compiled into this binary. Config files
// select an ID, never a command or a permission policy.
package adapter

import (
	"fmt"
	"os"
	"slices"
	"strings"
)

// Product contains only facts shared by more than one service. Installers,
// hook handlers and permission policies stay in the packages that own them.
type Product struct {
	enabled                   func() bool
	ID, Program, Herdr        string
	SessionEnv, Resume, Ready string
	Launch                    func(Launch) []string
	ShortModel                bool
	PaneArgs                  func() []string
	ChannelKey                string
	SandboxEnv                string
	Title                     string
	ProjectEnv                string
	Learnings                 func(home string) string
}

type Launch struct {
	Model, Effort, Session string
	Local                  bool
	Args                   []string
}

// Args after the first separator are user input, even when they look like options.
func (l Launch) HasFlag(flag string) bool {
	for _, a := range l.Args {
		if a == "--" {
			break
		}
		if a == flag {
			return true
		}
	}
	return false
}

func modelArgs(model string) []string {
	if model == "" {
		return nil
	}
	return []string{"--model", model}
}

var products []Product

func register(p Product) {
	if p.ID == "" || p.Program == "" || p.Launch == nil {
		panic("incomplete adapter")
	}
	for _, old := range products {
		if old.ID == p.ID {
			panic("duplicate adapter: " + p.ID)
		}
	}
	products = append(products, p)
	slices.SortFunc(products, func(a, b Product) int { return strings.Compare(a.ID, b.ID) })
}

// Native returns the stable order for install --agent all. Test adapters
// must always be selected explicitly.
func Native() []string { return names(false) }
func Names() []string  { return names(true) }

func names(explicit bool) []string {
	ids := make([]string, 0, len(products))
	for _, p := range products {
		if p.enabled == nil || explicit && p.enabled() {
			ids = append(ids, p.ID)
		}
	}
	return ids
}

// Lookup returns a zero value for unavailable adapters. Callers that perform
// actions must require an explicit binding before acting.
func Lookup(id string) Product {
	for _, p := range products {
		if p.ID == id && (p.enabled == nil || p.enabled()) {
			return p
		}
	}
	return Product{}
}

func SessionKeys() []string {
	var keys []string
	for _, p := range products {
		if p.SessionEnv != "" {
			keys = append(keys, p.SessionEnv)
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

// Bindings are populated by the service's product files at package init.
// Unknown and disabled products never inherit another adapter's handler.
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

// Native hooks are invoked directly by the original host. Bridges pass the
// product ID and normalized paths to each shared handler explicitly.
func HookHost() Product {
	if id := os.Getenv("AI_HARNESS_HOOK_AGENT"); id != "" {
		return Lookup(id)
	}
	return Lookup(Default())
}

func ProjectDir() string {
	if path := os.Getenv("AI_HARNESS_PROJECT_DIR"); path != "" {
		return path
	}
	if key := HookHost().ProjectEnv; key != "" {
		return os.Getenv(key)
	}
	return ""
}

func SandboxKeys() []string {
	var names []string
	for _, p := range products {
		if p.SandboxEnv != "" {
			names = append(names, p.SandboxEnv)
		}
	}
	return names
}
