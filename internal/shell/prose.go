package shell

import (
	"regexp"
	"strings"
)

// The delimiter must be quoted. Otherwise the shell runs substitutions in the text.
var writesProse = regexp.MustCompile(`^(?:[^'"#<]*(?:&&|;))?[ \t]*cat[ \t]*>>?[ \t]*(?:"[^"]+\.(?:md|txt)"|'[^']+\.(?:md|txt)'|[^\s;&|<>()'"]+\.(?:md|txt))[ \t]*<<(-?)[ \t]*(?:'([\w.-]+)'|"([\w.-]+)")[ \t]*$`)

// WithoutProse drops text that the command saves to Markdown and text files.
// Other files stay, because a later command may run them without naming them.
func WithoutProse(command string) string {
	lines := strings.Split(command, "\n")
	var kept []string
	for i := 0; i < len(lines); i++ {
		m := writesProse.FindStringSubmatch(lines[i])
		// CMake runs its .txt files, and a continued line may not start with cat.
		if strings.Contains(lines[i], "CMakeLists.txt") || i > 0 && strings.HasSuffix(lines[i-1], "\\") {
			m = nil
		}
		if m == nil && strings.Contains(lines[i], "<<") {
			return strings.Join(append(kept, lines[i:]...), "\n")
		}
		kept = append(kept, lines[i])
		if m == nil {
			continue
		}
		for i++; i < len(lines); i++ {
			line := lines[i]
			if m[1] == "-" {
				line = strings.TrimLeft(line, "\t")
			}
			if line == m[2]+m[3] {
				break
			}
		}
		if i == len(lines) {
			return command
		}
		kept = append(kept, lines[i])
	}
	return strings.Join(kept, "\n")
}
