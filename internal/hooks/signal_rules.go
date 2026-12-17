package hooks

import (
	"regexp"
	"strings"
)

var wrappers = strings.Fields(`
builtin caffeinate command env exec gtimeout nice noglob nohup stdbuf sudo time timeout
`)

var makeValueOpts = strings.Fields(`
--assume-new --assume-old --directory --file --include-dir --makefile --new-file --old-file --what-if -C -I -W
-f -o
`)

var makeOptionalValue = strings.Fields(`
--jobs --load-average -j -l
`)

var runners = map[string]bool{"asdf exec": true,
	"bundle exec": true,
	"hatch run":   true,
	"mise exec":   true,
	"npm exec":    true,
	"pdm run":     true,
	"pipenv run":  true,
	"pnpm dlx":    true,
	"pnpm exec":   true,
	"poetry run":  true,
	"pyenv exec":  true,
	"rbenv exec":  true,
	"rye run":     true,
	"uv run":      true,
	"yarn dlx":    true,
}

var singleRunners = strings.Fields(`
bunx corepack npx pnpx
`)

var pmValueOpts = strings.Fields(`
--cwd --dir --filter --prefix --workspace -C -F -w
`)

var nesting = strings.Fields(`
bash docker docker-compose podman sh ssh xargs zsh
`)

var keywords = strings.Fields(`
! ( do elif else if then until while {
`)

var testProgs = strings.Fields(`
ava bats jest karma mocha nox phpunit py.test pytest rspec tox vitest
`)

var typeProgs = strings.Fields(`
dmypy flow mypy pyright tsc vue-tsc
`)

var lintProgs = strings.Fields(`
actionlint biome black eslint flake8 gofmt golangci-lint hadolint isort markdownlint phpcs phpstan
pylint rubocop ruff shellcheck stylelint
`)

var buildProgs = strings.Fields(`
esbuild gradle gradlew mvn next rollup tsup vite webpack
`)

var infoFlags = strings.Fields(`
--help --version -V
`)

var notRunners = strings.Fields(`
. [ [[ ack ag alias apt apt-get awk basename bash bat
brew bun case cat cd chmod chown code column cp curl cut
declare df diff dirname docker docker-compose done du echo egrep env esac
eval export false fd fgrep fi file find for function gh git
grep head herdr history in jq kill less ln local ls man
mkdir more mv nl npm nvim od open osascript pbcopy pip pip3
pkill pnpm podman popd printf ps pushd read readlink realpath rg rm
rmdir rsync say scp sed select set sh sleep sort source ssh
stat strings sudo tail tar tee test time timeout tmux touch tr
trap tree true type uniq unset unzip vi vim wait wc wget
whereis which xargs xxd yarn yq zip zsh claude codex fake-agent
`)

var corrections = []struct {
	category string
	pattern  *regexp.Regexp
}{
	{"wrong-target", regexp.MustCompile(`(?:そっち|それ|こっち|そこ|これ)じゃな[くい]`)},
	{"wrong-target", regexp.MustCompile(`^(?:(?:あ|あっ|あー|いや|いやー|いやいや|うーん|ごめん|えっ|え|ちょっと|まって|待って)[、,。!！\s]*)*(?:そうじゃな|そうではな)`)},
	{"wrong-target", regexp.MustCompile(`別の?(?:セッション|プロジェクト|リポジトリ|リポ|[Ii]ssue|イシュー|ブランチ|PR)`)},
	{"negation", regexp.MustCompile(`^(?:(?:あ|あっ|あー|いや|いやー|いやいや|うーん|ごめん|えっ|え|ちょっと|まって|待って)[、,。!！\s]*)*(?:違う|ちがう|違います|違くて)`)},
	{"negation", regexp.MustCompile(`^(?:(?:あ|あっ|あー|いや|いやー|いやいや|うーん|ごめん|えっ|え|ちょっと|まって|待って)[、,。!！\s]*)*いや.{0,40}じゃなくて`)},
	{"negation", regexp.MustCompile(`(?:ちょっと|全然|まったく|全く)違う(?:な|ね|よ|って|$)`)},
	{"negation", regexp.MustCompile(`(?:これ|それ|あれ|そっち|こっち|そこ|(?:その|この|今の)[^。、\s]{1,12})(?:は|も|って|、)?\s*(?:違う|違います|ちがう)`)},
	{"negation", regexp.MustCompile(`間違(?:って|えて)(?:る|いる|ます|います)(?:よ|ね|じゃ|って|[。、!！?？\s]|$)`)},
	{"revert", regexp.MustCompile(`元に戻して|戻して`)},
	{"redo", regexp.MustCompile(`やり直し|やりなおし`)},
	{"negation", regexp.MustCompile(`(?i)that'?s wrong|you broke|not what i|don'?t do that`)},
	{"revert", regexp.MustCompile(`(?i)undo (?:this|that|it)`)},
	{"wrong-target", regexp.MustCompile(`(?i)wrong (?:file|repo|repository|project|issue|branch|session)|not that one`)},
}

var testScript = regexp.MustCompile(`(^|/)(tests?|spec)/[^ ]+\.(py|sh|js|mjs|ts)$|(^|[-_./])(tests?|specs?)([-_.][^/ ]*)?\.(py|sh|js|mjs|ts)$`)

var missing = regexp.MustCompile("(?m:(?:^|\\s)(?:zsh|\\(eval\\):\\d+|[^\\s:\"'`()]+:\\d+): command not found: (\\S.*?)\\s*$)|command not found: ([^\\s\"'`]+)|(?:^|\\s)(?:-?(?:[^\\s:]*/)?(?:ba|a|k|mk)?sh(?:: line \\d+)?|[^\\s:\"'`()]+: line \\d+): [ \\t]*([^\\s:](?:[^:\\n]|:\\S)*?)[ \\t]*: (?:command )?not found|(?:^|\\s)(?:[^\\s:]*/)?(?:sh|dash|ash|[^\\s:/]+\\.sh): \\d+: [ \\t]*([^\\s:](?:[^:\\n]|:\\S)*?)[ \\t]*: not found|(?m:(?:^[ \\t]*|:[ \\t]*)([^\\s:`'\"()<>|;&$\\\\]+): command not found\\s*$)")

var failureEvidence = regexp.MustCompile(`(?i)(\bFAIL(ED|URE)?\b|\berror[: ]|\berrors?\b|\bnpm ERR!|Traceback|panic:|assertion|✗|❌|exit (code|status) [1-9]|tests? failed|cannot find|not found|ELIFECYCLE|Error \d)`)

var mechanical = regexp.MustCompile(`^(?:<[a-z][a-z0-9_-]*[\s>/]|\[HERDR-WORKER\]|\[Subagent|\[Request interrupted|Another Claude session sent a message|This session is being continued from a previous conversation|A durable run needs attention|Caveat: The messages below|/[A-Za-z][\w:-]*(?:\s|$))`)

var differenceQuestion = regexp.MustCompile(`(?:何|なに|どこ|どう|どれ|どの)[^。]{0,8}(?:違う|違い|ちが)|違い(?:は|が|って)|違う(?:の|んだっけ|んですか|か)(?:[？?]|$|な|ね[？?])|違います?か[？?]?|違う[？?]|(?:^|[^っ])と(?:は|も)?違う`)

var wrapperValues = map[string][]string{
	"env":        strings.Fields("--chdir --split-string --unset -C -S -u"),
	"sudo":       strings.Fields("--chdir --command-timeout --group --host --other-user --prompt --role --type --user -C -D -T -U -g -h -p -r -t -u"),
	"nice":       strings.Fields("--adjustment -n"),
	"timeout":    strings.Fields("--kill-after --signal -k -s"),
	"gtimeout":   strings.Fields("--kill-after --signal -k -s"),
	"caffeinate": strings.Fields("-t -w"),
}
