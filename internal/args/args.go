// Package args parses the common long-option syntax of the harness CLI.
package args

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

type Style int

const (
	Lenient Style = iota
	Strict
	Argparse
)

type Args struct {
	Pos    []string
	Values map[string][]string
}

func (a Args) Has(k string) bool   { return len(a.Values[k]) > 0 }
func (a Args) Get(k string) string { return a.Default(k, "") }
func (a Args) Default(k, d string) string {
	if v := a.Values[k]; len(v) > 0 {
		return v[len(v)-1]
	}
	return d
}
func (a Args) Exclusive(keys ...string) error {
	found := false
	for _, k := range keys {
		if a.Has(k) {
			if found {
				return fmt.Errorf("Choose at most one of %s", strings.Join(keys, ", "))
			}
			found = true
		}
	}
	return nil
}
func Parse(argv []string, options, switches string, style Style) (Args, error) {
	a := Args{Values: map[string][]string{}}
	opts, flags := strings.Fields(options), strings.Fields(switches)
	for len(argv) > 0 {
		s := argv[0]
		argv = argv[1:]
		if s == "--" {
			a.Pos = append(a.Pos, argv...)
			break
		}
		if !strings.HasPrefix(s, "--") {
			if style != Lenient && s != "-" && strings.HasPrefix(s, "-") {
				if _, err := strconv.ParseInt(s, 10, 64); style == Argparse || err != nil {
					return a, fmt.Errorf("Unknown option: %s", s)
				}
			}
			a.Pos = append(a.Pos, s)
			continue
		}
		k, v, inline := strings.Cut(s, "=")
		if slices.Contains(opts, k) {
			if !inline {
				if len(argv) == 0 || strings.HasPrefix(argv[0], "--") {
					return a, fmt.Errorf("Missing value for %s", k)
				}
				v, argv = argv[0], argv[1:]
			}
		} else if inline || !slices.Contains(flags, k) {
			return a, fmt.Errorf("Unknown option: %s", s)
		}
		a.Values[k] = append(a.Values[k], v)
	}
	return a, nil
}
