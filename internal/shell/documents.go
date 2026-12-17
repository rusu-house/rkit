package shell

import (
	"path/filepath"
	"regexp"
	"strings"
)

const filePath = `("[^"]+"|'[^']+'|[^\s;&|<>()'"]+)`
const literalDocument = `<<(-?)[ \t]*(?:'([\w.-]+)'|"([\w.-]+)")`

// The delimiter must be quoted. Otherwise the shell runs substitutions in the text.
var writesText = regexp.MustCompile(`^(?:[^'"#]*(?:&&|;))?[ \t]*cat[ \t]*(?:>>?[ \t]*` + filePath + `[ \t]*` + literalDocument + `|` + literalDocument + `[ \t]*>>?[ \t]*` + filePath + `)[ \t]*$`)
var statement = regexp.MustCompile(`\n|;|&&|\|\|`)
var readsFile = regexp.MustCompile(`^\s*(?:git\s+(?:-C\s+\S+\s+)?(?:add|commit)|gh\s+(?:pr|issue|release)|wc|ls|gofmt)\s[^|&<>()` + "`" + `]*$`)

// WithoutWrittenText drops text that the command only saves to files.
// It keeps everything if the command uses one of them again, other than to read it.
func WithoutWrittenText(command string) string {
	lines := strings.Split(command, "\n")
	var kept, files []string
	for i := 0; i < len(lines); i++ {
		kept = append(kept, lines[i])
		m := writesText.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		end := i + 1
		for end < len(lines) {
			line := lines[end]
			if m[2]+m[5] == "-" {
				line = strings.TrimLeft(line, "\t")
			}
			if line == m[3]+m[4]+m[6]+m[7] {
				break
			}
			end++
		}
		if end == len(lines) {
			return command
		}
		kept = append(kept, lines[end])
		files = append(files, filepath.Base(strings.Trim(m[1]+m[8], `'"`)))
		i = end
	}
	rest := strings.Join(kept, "\n")
	parts := statement.Split(strings.ReplaceAll(rest, "\\\n", " "), -1)
	for _, file := range files {
		if strings.Contains(file, "$") {
			return command
		}
		for _, part := range parts {
			if strings.Contains(part, file) && !writesText.MatchString(part) && !readsFile.MatchString(part) {
				return command
			}
		}
	}
	return rest
}
