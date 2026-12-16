package review

import "bytes"

// Diff returns a comparable patch. Two commits with the same Diff carry the
// same change, even if their bases differ elsewhere.
func Diff(cwd, from, to string) ([]byte, error) {
	raw, err := git(cwd, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "-U3", from, to, "--")
	if err != nil {
		return nil, err
	}
	return normalizeDiff(raw), nil
}

// Keep every byte of context and line endings. Hunk offsets can move, and
// only binary patches need the index line to identify their original bytes.
func normalizeDiff(raw []byte) []byte {
	var result bytes.Buffer
	lines := bytes.Split(raw, []byte("\n"))
	for len(lines) > 0 {
		end := 0
		binary := false
		for end < len(lines) {
			line := lines[end]
			if end > 0 && bytes.HasPrefix(line, []byte("diff --git ")) {
				break
			}
			if bytes.HasPrefix(line, []byte("Binary files ")) || bytes.HasPrefix(line, []byte("GIT binary patch")) {
				binary = true
			}
			end++
		}
		for _, line := range lines[:end] {
			switch {
			case bytes.HasPrefix(line, []byte("@@")):
				line = []byte("@@")
			case !binary && bytes.HasPrefix(line, []byte("index ")):
				continue
			}
			result.Write(line)
			result.WriteByte('\n')
		}
		lines = lines[end:]
	}
	return result.Bytes()
}
