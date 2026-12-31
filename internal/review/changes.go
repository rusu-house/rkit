package review

import (
	"rkit/internal/core"
	"strings"
)

// plainDiff ignores the diff tools that the user configured.
var plainDiff = []string{"--no-ext-diff", "--no-textconv", "--no-color"}

// changes returns the git command that shows what the branch added after a
// reviewed commit. Commits that came from the base are left out, and a merge
// shows only how its conflicts were resolved.
func changes(since, base, head string) []string {
	if base == "" {
		return []string{"diff", since + ".." + head}
	}
	return []string{"log", "-p", "--remerge-diff", "--no-show-signature", "--format=", since + ".." + head, "^" + base}
}

func diffCommand(since, base, head string) string {
	return "git " + strings.Join(changes(core.Clip(since, 12), core.Clip(base, 12), core.Clip(head, 12)), " ")
}

// mergedBase returns the base commit that was merged in after since, if any.
func (r reviewRun) mergedBase(since, head string) string {
	cwd := core.Str(r.spec["cwd"])
	merged := gitValue(cwd, "merge-base", core.Str(r.trigger["base"]), head)
	if merged == "" || ancestor(cwd, merged, since) {
		return ""
	}
	return merged
}
