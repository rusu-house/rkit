package review

import (
	"ai-harness/internal/agents"
	"ai-harness/internal/core"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const unreadableHead = "Cannot verify gh pr create with --head or -H in the command. Use the current branch and pass text via --body-file."

var createPR = regexp.MustCompile("(?i)(?:(?:^|[\\n;&|(`{!]|\\$\\(|(?:^|[\\s;|])\\(?[^\\s()]*\\)|\\b(?:ba|z|da|k)?sh\\s+(?:-\\w+\\s+)*-\\w*c\\s*['\\\"]?|\\beval\\s*['\\\"]?)\\s*(?:(?:if|elif|while|until|then|do|else)\\s+)*(?:(?:\\w+=(?:'[^']*'|\\\"[^\\\"]*\\\"|[^\\s;&|]*)|(?:\\d*|\\{[A-Za-z_]\\w*\\})(?:&>>?|<<<?|>>|<&|>&|<>|>\\||[<>])\\s*(?:'[^']*'|\\\"[^\\\"]*\\\"|\\$\\([^()]*\\)|`[^`]*`|\\\\.|[^\\s;&|<>()'\\\"`\\\\])+)\\s+)*|\\b(?:then|do|else|time|xargs|exec)\\s+)(?:(?:sudo|env|command|nice|nohup|time|timeout|stdbuf|noglob|builtin|exec|xargs)\\b[^\\n;&|]*?\\s)?['\"]?(?:\\S*/)?gh\\b['\"]?(?:\\s+-\\S+(?:\\s+[^-\\s]\\S*)?)*\\s+pr\\s+(?:create|new)\\b")

var headOption = regexp.MustCompile("--head\\b|-[defw]*H")
var skipOption = regexp.MustCompile("AI_HARNESS_REVIEW_SKIP=('[^']*'|\"[^\"]*\"|[^\\s;&|]*)")
var cdTarget = regexp.MustCompile("(?:^|[\\n;&|(])\\s*cd\\s+(\"[^\"]*\"|'[^']*'|[^\\s;&|)]+)")

type site struct {
	cwd, verb, remote, source, branch string
	refusal, skip                     string
	skipped                           bool
}

func sites(command, cwd string) []site {
	push, ok := agents.ReadPush(command)
	if !ok {
		return []site{{verb: "git push", cwd: cwd, refusal: agents.UnreadablePush}}
	}
	if push != nil {
		return pushSites(push, command, cwd)
	}
	var found []site
	for _, match := range createPR.FindAllStringIndex(command, -1) {
		s := site{verb: "gh pr create", cwd: cwd, source: "HEAD"}
		for _, step := range cdTarget.FindAllStringSubmatch(command[:match[0]], -1) {
			dir := core.ExpandHome(strings.Trim(step[1], "'\""))
			if filepath.IsAbs(dir) {
				s.cwd = dir
			} else {
				s.cwd = filepath.Join(s.cwd, dir)
			}
		}
		if headOption.MatchString(strings.ReplaceAll(command, "\\\n", "")) {
			head, ok := createdHead(command)
			if !ok {
				s.refusal = unreadableHead
				s.source = ""
				if !slices.Contains(found, s) {
					found = append(found, s)
				}
				continue
			}
			s.branch = head[strings.LastIndex(head, ":")+1:]
			if s.branch != "" {
				s.source = s.branch
			}
		}
		if m := skipOption.FindStringSubmatch(command[match[0]:match[1]]); m != nil {
			s.skipped = true
			s.skip = strings.Trim(m[1], "'\"")
		}
		if s.skipped || !slices.Contains(found, s) {
			found = append(found, s)
		}
	}
	return found
}

func pushSites(p *agents.Push, command, cwd string) []site {
	if p.DryRun || p.Delete {
		return nil
	}
	s := site{verb: "git push", cwd: p.Tree(cwd), source: "HEAD", skip: p.Skip, skipped: strings.HasPrefix(strings.TrimSpace(command), "AI_HARNESS_REVIEW_SKIP=")}
	if len(p.Operands) > 0 {
		s.remote = p.Operands[0]
	}
	if p.Bulk {
		s.source = ""
		s.refusal = "Cannot verify a bulk push. Push one branch at a time."
		return []site{s}
	}
	if len(p.Operands) < 2 {
		if p.Tags {
			return nil
		}
		return []site{s}
	}
	var found []site
	for _, spec := range p.Operands[1:] {
		src, dst, hasDest := strings.Cut(strings.TrimLeft(spec, "+"), ":")
		if src == "" {
			continue
		}
		if src == "@" {
			src = "HEAD"
		}
		if !hasDest {
			dst = src
		}
		dst = strings.TrimPrefix(strings.TrimPrefix(dst, "refs/heads/"), "heads/")
		if strings.HasPrefix(dst, "refs/") {
			continue
		}
		if dst == "HEAD" {
			dst = ""
		}
		s.source, s.branch = src, dst
		if s.skipped || !slices.Contains(found, s) {
			found = append(found, s)
		}
	}
	return found
}

// Options taking values can consume a word that looks like --head.
func createdHead(command string) (string, bool) {
	words, ok := agents.SimpleLine(command)
	if !ok {
		return "", false
	}
	create := -1
	for i := 0; i+1 < len(words); i++ {
		if words[i] == "pr" && (words[i+1] == "create" || words[i+1] == "new") {
			create = i
			break
		}
	}
	if create <= 0 {
		return "", false
	}
	before := words[:create]
	isGH := func(name string) bool {
		return !agents.Assignment(name) && strings.EqualFold(filepath.Base(name), "gh")
	}
	index := slices.IndexFunc(before, func(word string) bool { return !agents.Assignment(word) })
	if index < 0 {
		return "", false
	}
	// A wrapper can name gh more than once. Accept a single unambiguous
	// executable, or a direct gh invocation with a repository named gh.
	if !isGH(before[index]) {
		index = slices.IndexFunc(before, isGH)
		if index < 0 || slices.ContainsFunc(before[index+1:], isGH) {
			return "", false
		}
	}
	if slices.Contains(before[index+1:], "--") {
		return "", false
	}
	head := ""
	words = words[index+1:]
	for len(words) > 0 {
		arg := words[0]
		words = words[1:]
		if arg == "--" {
			break
		}
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		flag, value, inline := strings.Cut(arg, "=")
		if strings.HasPrefix(arg, "--") {
			if slices.Contains(strings.Fields("--draft --dry-run --editor --fill --fill-first --fill-verbose --help --no-maintainer-edit --web"), flag) {
				continue
			}
			if !slices.Contains(strings.Fields("--assignee --attach --base --body --body-file --head --label --milestone --project --recover --repo --reviewer --template --title"), flag) {
				return "", false
			}
		} else {
			letters := strings.TrimLeft(arg[1:], "defhw")
			if letters == "" {
				continue
			}
			if !strings.Contains("aBbFHlmpRrTt", letters[:1]) {
				return "", false
			}
			flag = "-" + letters[:1]
			value = letters[1:]
			inline = value != ""
			if len(value) > 1 {
				value = strings.TrimPrefix(value, "=")
			}
		}
		if !inline {
			if len(words) == 0 {
				return "", false
			}
			value, words = words[0], words[1:]
		}
		if flag == "--head" || flag == "-H" {
			head = value
		}
	}
	return head, true
}
