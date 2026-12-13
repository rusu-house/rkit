package config

import (
	"regexp"
	"strconv"
	"strings"
)

// Only edit complete, single-line fields in ordinary tables. Track strings,
// nested arrays and inline tables so their contents can never become keys.
type tomlLine struct {
	table, array, continues bool
	path                    []string
	value                   string
}
type tomlValue struct {
	depth int
	quote string
}

func (v *tomlValue) open() bool { return v.depth > 0 || v.quote != "" }
func (v *tomlValue) scan(text string) bool {
	for len(text) > 0 {
		if v.quote != "" {
			if strings.HasPrefix(text, v.quote) {
				text = text[len(v.quote):]
				if len(v.quote) == 3 {
					for i := 0; i < 2 && strings.HasPrefix(text, v.quote[:1]); i++ {
						text = text[1:]
					}
				}
				v.quote = ""
			} else if v.quote[0] == '"' && text[0] == '\\' && len(text) > 1 {
				text = text[2:]
			} else {
				text = text[1:]
			}
			continue
		}
		switch text[0] {
		case '#':
			return true
		case '"', '\'':
			v.quote = text[:1]
			if strings.HasPrefix(text, strings.Repeat(v.quote, 3)) {
				v.quote = text[:3]
			}
			text = text[len(v.quote):]
			continue
		case '[', '{':
			v.depth++
		case ']', '}':
			v.depth--
			if v.depth < 0 {
				return false
			}
		}
		text = text[1:]
	}
	return len(v.quote) != 1
}

var bareKey = regexp.MustCompile("^[A-Za-z0-9_-]+")

func tomlPath(text string) ([]string, string) {
	var path []string
	for {
		text = strings.TrimLeft(text, " \t")
		if text == "" {
			return nil, ""
		}
		var key string
		switch text[0] {
		case '\'':
			var found bool
			key, text, found = strings.Cut(text[1:], "'")
			if !found {
				return nil, ""
			}
		case '"':
			prefix, err := strconv.QuotedPrefix(text)
			if err != nil {
				return nil, ""
			}
			key, err = strconv.Unquote(prefix)
			if err != nil {
				return nil, ""
			}
			text = text[len(prefix):]
		default:
			key = bareKey.FindString(text)
			if key == "" {
				return nil, ""
			}
			text = text[len(key):]
		}
		path = append(path, key)
		text = strings.TrimLeft(text, " \t")
		if !strings.HasPrefix(text, ".") {
			return path, text
		}
		text = text[1:]
	}
}
func parseTOML(lines []string) ([]tomlLine, bool) {
	v := tomlValue{}
	result := make([]tomlLine, len(lines))
	for i, raw := range lines {
		line := strings.TrimSuffix(strings.TrimSuffix(raw, "\n"), "\r")
		if i == 0 {
			line = strings.TrimPrefix(line, "\ufeff")
		}
		if v.open() {
			if !v.scan(line) {
				return nil, false
			}
			continue
		}
		line = strings.TrimLeft(line, " \t")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		entry := &result[i]
		ending := ""
		if strings.HasPrefix(line, "[[") {
			entry.table = true
			entry.array = true
			ending = "]]"
			line = line[2:]
		} else if line[0] == '[' {
			entry.table = true
			ending = "]"
			line = line[1:]
		}
		path, rest := tomlPath(line)
		if path == nil {
			return nil, false
		}
		entry.path = path
		if entry.table {
			tail, ok := strings.CutPrefix(rest, ending)
			tail = strings.TrimLeft(tail, " \t")
			if !ok || tail != "" && tail[0] != '#' {
				return nil, false
			}
		} else {
			val, ok := strings.CutPrefix(rest, "=")
			if !ok || !v.scan(val) {
				return nil, false
			}
			entry.value = strings.TrimSpace(val)
			entry.continues = v.open()
		}
	}
	return result, !v.open()
}
