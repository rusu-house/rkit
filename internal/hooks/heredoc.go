package hooks

import (
	"path/filepath"
	"regexp"
	"strings"
)

var opens = regexp.MustCompile(`(?:^|[^<])<<-?\s*(?:'([^']+)'|"([^"]+)"|\\?([\w.-]+))`)
var runs = regexp.MustCompile("(?:^|[\\s;&|(`])['\"]?\\\\?(?:\\S*/)?(?:(?:ba|rba|z|da|k|mk|fi|tc|c|a)?sh|eval|source|sudo|doas|su|ssh)['\"]?(?:[\\s<;&|)]|$)|\\bchmod\\s|(?m:(?:\\||&&)[ \\t]*$)|\\bxargs\\b[^\\n;&|]*?\\s['\"]?\\\\?(?:\\S*/)?env\\b|" + commandPosition + "['\"]?(?:\\$\\(|`|\\.\\s|(?:at|batch|parallel|newgrp|sg|script|unshare|runuser)['\"]?(?:[\\s<;&|)]|$)|\\$(?:\\w+|\\{[^}]*\\})['\"]?(?:[\\s<;&|)]|$))")
var written = regexp.MustCompile("(?:>[>|]?|\\b(?:tee|sponge)\\s+(?:-\\S+\\s+)*|\\bdd(?:\\s+(?:[^\\s;&|<>i][^\\s;&|<>]*|i(?:[^\\s;&|<>f][^\\s;&|<>]*)?|if(?:[^\\s;&|<>=][^\\s;&|<>]*)?|if=['\"]?/(?:dev|proc)/[^\\s;&|<>]*))*?\\s+of=|\\b(?:install|cp)\\s[^\\n;&|]*?/(?:dev/(?:stdin|fd/0)|proc/self/fd/0)['\"]?\\s+)\\s*(?P<path>(?:[^\\s'\"`;&|<>()]|'[^']*'|\"[^\"]*\")+)")

// Drop only complete documents that are used as data. A script consumed
// by a shell or written out and executed later still needs the guard.
func withoutInertDocuments(command string) string {
	if !strings.Contains(command, "<<") {
		return command
	}
	lines := strings.Split(strings.ReplaceAll(command, "\r\n", "\n"), "\n")
	kept := []string{}
	for i := 0; i < len(lines); {
		line := lines[i]
		kept = append(kept, line)
		i++
		for i < len(lines) && (len(line)-len(strings.TrimRight(line, "\\")))%2 == 1 {
			line = line[:len(line)-1] + lines[i]
			kept = append(kept, lines[i])
			i++
		}
		if m := opens.FindStringSubmatch(line); m != nil {
			delimiter := m[1] + m[2] + m[3]
			for j := i; j < len(lines); j++ {
				if strings.TrimSpace(lines[j]) == delimiter {
					// The shell runs substitutions in a document whose delimiter is not quoted.
					if body := strings.Join(lines[i:j], "\n"); m[3] != "" && !strings.Contains(m[0], "\\") && (strings.Contains(body, "$(") || strings.Contains(body, "`")) {
						kept = append(kept, lines[i:j+1]...)
					}
					i = j + 1
					break
				}
			}
		}
	}
	rest := strings.TrimSuffix(strings.Join(kept, "\n"), "\n")
	joined := strings.ReplaceAll(rest, "\\\n", "")
	if runs.MatchString(joined) {
		return command
	}
	var names []string
	for _, match := range written.FindAllStringSubmatch(joined, -1) {
		path := strings.NewReplacer("'", "", "\"", "").Replace(match[1])
		if base := filepath.Base(path); base != "." && base != "/" {
			names = append(names, regexp.QuoteMeta(base))
		}
	}
	if len(names) > 0 {
		execName, err := regexp.Compile(commandPosition + "['\"]?(?:[^\\s;&|<>()`]*/)?['\"]?(?:" + strings.Join(names, "|") + ")['\"]?(?:[\\s;&|<>()`]|$)")
		if err != nil || execName.MatchString(joined) {
			return command
		}
	}
	return rest
}
