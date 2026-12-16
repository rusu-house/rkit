package config

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"rkit/internal/core"
	"slices"
	"strings"
	"unicode/utf8"
)

const Marker = "rkit-managed"

func snake(event string) string {
	var b strings.Builder
	for i, c := range event {
		if c >= 'A' && c <= 'Z' {
			if i != 0 {
				b.WriteByte('_')
			}
			c += 'a' - 'A'
		}
		b.WriteRune(c)
	}
	return b.String()
}
func HookKey(path, event string, group, handler int) string {
	return fmt.Sprintf("%s:%s:%d:%d", path, snake(event), group, handler)
}
func hookHash(event string, group, h object) string {
	timeout := h["timeout"]
	switch timeout.(type) {
	case int, uint64, float64:
	default:
		if _, ok := uintValue(timeout); !ok {
			timeout = 600
		}
	}
	id := object{"event_name": snake(event), "hooks": []any{object{
		"type": "command", "command": h["command"], "async": false, "timeout": timeout, "statusMessage": h["statusMessage"],
	}}}
	if group["matcher"] != nil {
		id["matcher"] = group["matcher"]
	}
	data, _ := core.EncodeJSON(id, false)
	return fmt.Sprintf("\"sha256:%x\"", sha256.Sum256(data[:len(data)-1]))
}
func header(key string) string {
	b, _ := core.EncodeJSON(key, false)
	return "[hooks.state." + strings.TrimSpace(string(b)) + "]"
}

type refusal int

const (
	inline refusal = iota + 1
	arrayTable
	unfamiliar
	unreadable
)

type fieldInfo struct {
	lines      []string
	eol        string
	pos, table int
	value      *string
	blocked    refusal
}

func (f *fieldInfo) locate(text, key, field string) refusal {
	f.lines = strings.SplitAfter(text, "\n")
	if n := len(f.lines); f.lines[n-1] == "" {
		f.lines = f.lines[:n-1]
	}
	f.eol = "\n"
	if len(f.lines) > 0 && strings.HasSuffix(f.lines[0], "\r\n") {
		f.eol = "\r\n"
	}
	parsed, ok := parseTOML(f.lines)
	if !ok {
		return unreadable
	}
	f.table = -1
	f.pos = -1
	var section []string
	target := []string{"hooks", "state", key}
	for i, line := range parsed {
		if line.path == nil {
			continue
		}
		path := line.path
		if line.table {
			if f.table >= 0 {
				break
			}
			section = path
			if !line.array && slices.Equal(path, target) {
				f.table = i
				continue
			}
			if line.array && slices.Equal(path, target[:2]) {
				f.blocked = inline
			}
			if line.array && slices.Equal(path, target[:1]) && f.blocked != inline {
				f.blocked = arrayTable
			}
		} else {
			if f.table >= 0 && path[0] == field {
				if len(path) != 1 || line.continues {
					return unfamiliar
				}
				f.pos = i
				f.value = &line.value
				return 0
			}
			if (len(section) == 0 && (slices.Equal(path, target[:1]) || len(path) >= 2 && slices.Equal(path[:2], target[:2]))) || slices.Equal(section, target[:1]) && path[0] == "state" {
				f.blocked = inline
			}
			path = slices.Concat(section, path)
		}
		if len(path) >= 3 && slices.Equal(path[:3], target) && f.blocked == 0 {
			f.blocked = unfamiliar
		}
	}
	return 0
}

type refusals map[refusal]object

func (r refusals) record(reason refusal, key string) {
	if r[reason] == nil {
		r[reason] = object{}
	}
	r[reason][header(key)] = true
}
func (r refusals) report(path string) {
	for reason := inline; reason <= unreadable; reason++ {
		if len(r[reason]) == 0 {
			continue
		}
		var message string
		switch reason {
		case inline:
			message = "Cannot update inline hooks.state"
		case arrayTable:
			message = "Cannot update hooks defined as [[hooks]]"
		case unfamiliar:
			message = "Unrecognized hooks.state table: " + strings.Join(core.SortedKeys(r[reason]), ", ")
		case unreadable:
			message = path + ": incomplete TOML. File left unchanged."
		}
		fmt.Fprintln(os.Stderr, "Cannot update hook trust. Approve via /hooks: "+message)
	}
}
func (r refusals) set(text, key, field string, value *string) string {
	var f fieldInfo
	if reason := f.locate(text, key, field); reason != 0 {
		r.record(reason, key)
		return text
	}
	lines := f.lines
	switch {
	case value == nil:
		if f.pos < 0 {
			return text
		}
		lines = slices.Delete(lines, f.pos, f.pos+1)
	case f.pos >= 0:
		ending := f.eol
		if strings.HasSuffix(lines[f.pos], "\r\n") {
			ending = "\r\n"
		} else if strings.HasSuffix(lines[f.pos], "\n") {
			ending = "\n"
		}
		lines[f.pos] = field + " = " + *value + ending
	case f.table >= 0:
		lines = slices.Insert(lines, f.table+1, field+" = "+*value+f.eol)
	default:
		if f.blocked != 0 {
			r.record(f.blocked, key)
			return text
		}
		for len(lines) > 0 && strings.Trim(lines[len(lines)-1], "\r\n") == "" {
			lines = lines[:len(lines)-1]
		}
		if len(lines) > 0 {
			lines = append(lines, f.eol)
		}
		lines = append(lines, header(key)+f.eol, field+" = "+*value+f.eol)
	}
	for i, line := range lines {
		if !strings.HasSuffix(line, "\n") {
			lines[i] += f.eol
		}
	}
	return strings.Join(lines, "")
}

// UpdateTrust carries existing approvals when removing a managed hook shifts
// a personal hook's indices. Values always come from the original snapshot.
func UpdateTrust(original, path string, events object, moves [][2]string, ours func(object) bool, inherited func(string) bool) (string, bool) {
	text := original
	rejected := refusals{}
moveLoop:
	for _, move := range moves {
		fields := []string{"trusted_hash", "enabled"}
		var old [2]fieldInfo
		for i, k := range fields {
			if why := old[i].locate(original, move[0], k); why != 0 {
				rejected.record(why, move[0])
				continue moveLoop
			}
		}
		for i, k := range fields {
			text = rejected.set(text, move[1], k, old[i].value)
		}
	}
	for _, event := range core.SortedKeys(events) {
		for gi, group := range core.Array(events[event]) {
			for hi, entry := range core.Array(core.Obj(group)["hooks"]) {
				h := core.Obj(entry)
				if h["statusMessage"] != Marker || !ours(h) {
					continue
				}
				key := HookKey(path, event, gi, hi)
				hash := hookHash(event, core.Obj(group), h)
				text = rejected.set(text, key, "trusted_hash", &hash)
				if inherited(key) {
					text = rejected.set(text, key, "enabled", nil)
				}
			}
		}
	}
	rejected.report(filepath.Join(filepath.Dir(path), "config.toml"))
	return text, len(rejected) == 0
}

// Approval values are booleans or quoted SHA-256 digests, neither of
// which can contain a comment delimiter.
func approvalValue(raw string) string {
	value, _, _ := strings.Cut(raw, "#")
	value = strings.TrimSpace(value)
	if len(value) >= 2 && value[0] == '\'' && value[len(value)-1] == '\'' {
		return `"` + value[1:len(value)-1] + `"`
	}
	return value
}

// CheckHookTrust only reads existing approvals. Only setup may issue new ones.
func CheckHookTrust(home string, hooks object, required []string, ours func(object) bool) error {
	path := filepath.Join(home, "config.toml")
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !utf8.Valid(b) {
		return fmt.Errorf("%s: invalid UTF-8", path)
	}
	text := string(b)
	definitions, err := filepath.Abs(filepath.Join(home, "hooks.json"))
	if err != nil {
		return err
	}
	for _, event := range required {
		count := 0
		for gi, group := range core.Array(core.Obj(hooks["hooks"])[event]) {
			g := core.Obj(group)
			for hi, entry := range core.Array(g["hooks"]) {
				h := core.Obj(entry)
				if h["statusMessage"] != Marker {
					continue
				}
				count++
				if !ours(h) || h["type"] != "command" || g["matcher"] != nil || (h["async"] != nil && h["async"] != false) {
					return fmt.Errorf("unexpected managed hook for %s", event)
				}
				key := HookKey(definitions, event, gi, hi)
				var hash, enabled fieldInfo
				if hash.locate(text, key, "trusted_hash") != 0 || hash.value == nil || approvalValue(*hash.value) != hookHash(event, g, h) {
					return fmt.Errorf("missing or outdated hook approval for %s", event)
				}
				if enabled.locate(text, key, "enabled") != 0 || enabled.value != nil && approvalValue(*enabled.value) != "true" {
					return fmt.Errorf("hook disabled or invalid for %s", event)
				}
			}
		}
		if count != 1 {
			return fmt.Errorf("%s: expected one managed hook for %s", definitions, event)
		}
	}
	return nil
}
