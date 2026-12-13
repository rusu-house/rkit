package advisor

import (
	"ai-harness/internal/args"
	"ai-harness/internal/config"
	"ai-harness/internal/core"
	"ai-harness/internal/provider"
	"errors"
	"fmt"
	"os"
	"strconv"
)

func thread(path, name, cwd string, a args.Args) (object, error) {
	seat, e := strconv.ParseUint(a.Default("--seat", "0"), 10, 64)
	if e != nil {
		return nil, errors.New("--seat requires a number")
	}
	if t, e := core.Object(path); e == nil {
		id := str(t["session"])
		s, e := os.Stat(str(t["cwd"]))
		kind := str(t["kind"])
		resumable := provider.Reopen(kind, id) != ""
		if e != nil || !s.IsDir() || config.Require(kind) != nil || (resumable && (len(id) > 64 || !slug.MatchString(id))) {
			return nil, fmt.Errorf("Cannot read advisor thread '%s'. Choose another --thread.", name)
		}
		if a.Has("--seat") && fmt.Sprint(t["seat"]) != fmt.Sprint(seat) {
			return nil, fmt.Errorf("Thread '%s' belongs to seat %v. Use another --thread to switch seats.", name, t["seat"])
		}
		return t, nil
	}
	seats, e := config.Resolve("", "advise", "", "", "", true)
	if e != nil {
		return nil, e
	}
	if seat >= uint64(len(seats)) {
		return nil, fmt.Errorf("Unknown seat %d. Configured seats: %d", seat, len(seats))
	}
	choice := seats[seat]
	return object{"name": name, "seat": seat, "kind": choice["kind"], "model": choice["model"], "effort": choice["effort"], "asks": 0, "cwd": cwd}, nil
}
func record(path string, t object, question, reply string) error {
	b, e := os.ReadFile(path)
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	text := string(b)
	if text == "" {
		effort, ok := t["effort"].(string)
		if !ok {
			effort = "default"
		}
		text = fmt.Sprintf("# Advisor thread %s\n\n- advisor: %s / %s (effort %s)\n", t["name"], t["kind"], t["model"], effort)
		if cmd := provider.Reopen(str(t["kind"]), str(t["session"])); cmd != "" {
			text += fmt.Sprintf("- reopen: \x60%s\x60\n", cmd)
		}
	}
	text += fmt.Sprintf("\n## Question %v (%s)\n\n%s\n\n## Answer %v\n\n%s\n", t["asks"], core.Timestamp(), question, t["asks"], reply)
	return core.AtomicText(path, []byte(text))
}
