package workertools

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type ghRule struct {
	name, alone, valued string
	max                 int
}

// Keep the accepted flags explicit. A new gh flag needs review before workers can use it.
var commands = []ghRule{
	{"pr view", "-c --comments", "-q --jq --json -t --template", 1},
	{"pr list", "-d --draft", "--app -a --assignee -A --author -B --base -H --head -q --jq --json -l --label -L --limit -s --state -t --template", 0},
	{"pr diff", "--name-only --patch", "--color", 1},
	{"pr checks", "--required", "-q --jq --json -t --template", 1},
	{"issue view", "-c --comments", "-q --jq --json -t --template", 1},
	{"issue list", "", "--app -a --assignee -A --author -q --jq --json -l --label -L --limit --mention -m --milestone -s --state -t --template", 0},
	{"run view", "--exit-status --log --log-failed -v --verbose", "-a --attempt -j --job -q --jq --json -t --template", 1},
	{"run list", "-a --all", "-b --branch -c --commit --created -e --event -q --jq --json -L --limit -s --status -t --template -u --user -w --workflow", 0},
	{"workflow view", "-y --yaml", "-r --ref", 1},
	{"workflow list", "-a --all", "-q --jq --json -L --limit -t --template", 0},
	{"release view", "", "-q --jq --json -t --template", 1},
	{"release list", "--exclude-drafts --exclude-pre-releases", "-q --jq --json -L --limit -O --order -t --template", 0},
	{"label list", "", "-q --jq --json -L --limit --order -S --search --sort -t --template", 0},
	{"api", "-i --include --paginate --slurp --silent", "-q --jq -t --template -H --header", 1},
}

func commandNames() string {
	names := make([]string, len(commands))
	for i, rule := range commands {
		names[i] = rule.name
	}
	return strings.Join(names, ", ")
}
func among(list, name string) bool { return slices.Contains(strings.Fields(list), name) }

var digits = regexp.MustCompile("^[0-9]+$")
var dateRange = regexp.MustCompile("^[a-zA-Z0-9:.+<>=*-]+$")

func plain(value string) bool {
	return value != "" && !strings.HasPrefix(value, "/") && !strings.Contains(value, "..") && !strings.Contains(value, "://") && !strings.ContainsAny(value, "%?#\\\"") && strings.IndexFunc(value, func(c rune) bool { return unicode.IsControl(c) || c != ' ' && unicode.IsSpace(c) }) < 0
}

func endpoint(repo, path string) bool {
	route, _, _ := strings.Cut(path, "?")
	route = strings.TrimPrefix(route, "/")
	parts := strings.Split(route, "/")
	if len(parts) < 3 || parts[0] != "repos" || strings.ContainsAny(route, "%{}\\:") || strings.ContainsAny(path, "# ") {
		return false
	}
	// Repository identifiers accept ASCII case differences only.
	name := parts[1] + "/" + parts[2]
	if !slug.MatchString(name) || !strings.EqualFold(name, repo) {
		return false
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return len(parts) == 3 || len(parts[3]) != len("forks") || !strings.EqualFold(parts[3], "forks")
}

func (r ghRule) allows(flag, value string) bool {
	switch {
	case r.name == "api" && among("-H --header", flag):
		return strings.HasPrefix(strings.ToLower(value), "accept:") && !strings.ContainsAny(value, "\r\n")
	case among("-L --limit --attempt -j --job", flag) || r.name == "run view" && flag == "-a":
		return digits.MatchString(value)
	case flag == "--created":
		return dateRange.MatchString(value)
	default:
		return among("-q --jq -t --template --json -S --search", flag) || plain(value)
	}
}
func (r ghRule) positional(repo, arg string) bool {
	switch r.name {
	case "api":
		return endpoint(repo, arg)
	case "run view":
		return digits.MatchString(arg)
	}
	return plain(arg) || (strings.HasPrefix(r.name, "pr ") || strings.HasPrefix(r.name, "issue ")) && strings.HasPrefix(arg, "#") && digits.MatchString(arg[1:])
}

func ghArgs(repo string, asked []string) ([]string, error) {
	api := len(asked) > 0 && asked[0] == "api"
	count := min(2, len(asked))
	if api {
		count = 1
	}
	name := strings.Join(asked[:count], " ")
	i := slices.IndexFunc(commands, func(r ghRule) bool { return r.name == name })
	if i < 0 {
		return nil, fmt.Errorf("gh_read runs only: %s", commandNames())
	}
	rule := commands[i]
	run := strings.Split(name, " ")
	if api {
		run = append(run, "--hostname", "github.com", "--method", "GET")
	} else {
		run = append(run, "--repo", "github.com/"+repo)
	}
	others := 0
	for pos := count; pos < len(asked); pos++ {
		arg := asked[pos]
		if !strings.HasPrefix(arg, "-") {
			others++
			if others > rule.max || !rule.positional(repo, arg) {
				if api {
					return nil, fmt.Errorf("gh_read api reads one path under repos/%s/", repo)
				}
				return nil, fmt.Errorf("%s accepts up to %d positional arguments (numbers or plain names)", name, rule.max)
			}
			run = append(run, arg)
			continue
		}
		flag, value, attached := arg, "", false
		if strings.HasPrefix(arg, "--") {
			flag, value, attached = strings.Cut(arg, "=")
		}
		if !among(rule.valued, flag) {
			if !attached && among(rule.alone, flag) {
				run = append(run, flag)
				continue
			}
			return nil, fmt.Errorf("%s: invalid flag %s. Use separate arguments. Allowed flags: %s %s", name, arg, rule.alone, rule.valued)
		}
		if !attached {
			pos++
			if pos == len(asked) {
				return nil, fmt.Errorf("%s needs a value", flag)
			}
			value = asked[pos]
		}
		if !rule.allows(flag, value) {
			return nil, fmt.Errorf("%s does not take that value here", flag)
		}
		run = append(run, flag, value)
	}
	if api && others != 1 {
		return nil, fmt.Errorf("gh_read api reads one path under repos/%s/", repo)
	}
	return run, nil
}

func (o offer) read(args object) (bool, string) {
	asked, ok := stringsOnly(args["args"])
	if !ok {
		return false, "args must be a list of strings"
	}
	run, err := ghArgs(o.repo, asked)
	if err != nil {
		return false, err.Error()
	}
	cache, err := os.MkdirTemp("", "gh-read-")
	if err != nil {
		return false, "gh did not run: no temporary folder"
	}
	defer os.RemoveAll(cache)
	env := environment(o.gh, "LANG", "XDG_CONFIG_HOME", "GH_CONFIG_DIR", "DBUS_SESSION_BUS_ADDRESS", "SSL_CERT_FILE", "SSL_CERT_DIR")
	env = append(env, "XDG_CACHE_HOME="+cache, "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "GH_PAGER=cat", "NO_COLOR=1")
	out, err := invoke(o.gh, env, nil, 90, run...)
	if err != nil {
		return false, "gh did not run: " + err.Error()
	}
	text := out.stdout
	if out.code != 0 || strings.TrimSpace(text) == "" {
		text += out.stderr
	}
	if len(text) > 100000 {
		end := 100000
		for !utf8.RuneStart(text[end]) {
			end--
		}
		text = text[:end] + "\n[cut here: narrow the output with --json fields, --jq or --log-failed]"
	}
	return out.code == 0, text
}
