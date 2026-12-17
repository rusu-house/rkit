package hooks

import "regexp"

type guardRule struct {
	id, operation, reason string
	pattern               *regexp.Regexp
}

var guardRules = []guardRule{
	{"root-delete", "delete", "Recursive deletion targets root, home, or all files", regexp.MustCompile(`(?i)\brm\s+(?:-\S+\s+)*-\S*[rf]\S*\s+(?:-\S+\s+)*['\"]?(?:/|~|\$\{?HOME\}?|\*)/?(?:[\s;&|'\"*]|$)`)},
	{"find-delete", "delete", "Bulk deletion or execution via find", regexp.MustCompile(`(?i)\bfind\b[^\n]*\s-delete\b|\bfind\b[^\n]*-exec\b[^\n]*\brm\b`)},
	{"fork-bomb", "shell", "fork bomb", regexp.MustCompile(`(?i):\(\)\s*\{\s*:\s*\|\s*:\s*&\s*\}\s*;\s*:`)},
	{"device-wipe", "device", "Destructive disk or device operation", regexp.MustCompile(`(?i)\bmkfs\b|\bdd\b[^\n]*\bof=/dev/|\b(?:shred|wipe)\b[^\n]*\s/dev/|\btruncate\b[^\n]*\s/dev/|>\s*/dev/(?:sd|nvme|disk|hd)`)},
	{"system-chmod", "chmod", "Unsafe permission change on a system directory", regexp.MustCompile(`(?i)\bchmod\s+-R\s+0*777\s+/(?:etc|usr|s?bin|var|lib|boot|dev|sys|proc|\s|$)`)},
	{"force-push", "push", "Force push blocked. Use --force-with-lease.", nil},
	{"pipe-to-shell", "shell", "Piping an unverified script into a shell", regexp.MustCompile(`(?i)\b(?:curl|wget|fetch)\b[^\n]*\|\s*(?:sudo\s+)?(?:bash|sh|zsh|fish|python3?|perl|node|ruby)\b`)},
	{"base64-to-shell", "shell", "Executing decoded base64 in a shell", regexp.MustCompile(`(?i)\bbase64\b[^\n]*-{1,2}d(?:ecode)?\b[^\n]*\|\s*(?:bash|sh|zsh|python3?|perl|node|ruby)\b`)},
	{"download-substitution", "shell", "Executing a download via command substitution", regexp.MustCompile(`(?i)\b(?:bash|sh|zsh|eval)\b[^\n]*\$\([^)]*\b(?:curl|wget)\b`)},
	{"permission-bypass", "launch", "Restart would bypass permissions", regexp.MustCompile(`(?i)--dangerously-skip-permissions\b|--bypass-permissions\b`)},
	{"exfiltration", "send", "Destination flagged for possible data exfiltration", regexp.MustCompile(`(?i)\b(?:curl|wget|nc|ncat|telnet)\b[^\n]*\b(?:ngrok|requestbin|webhook\.site|hookbin|pipedream|canarytokens|burpcollaborator)\b`)},
}

// The code must be a whole literal argument. A substitution could put the download itself in it.
var responseReader = regexp.MustCompile("\\|\\s*python3?\\s+(?:-m\\s+json\\.tool|-c\\s*(?:'[^']*'|\"(?:[^\"\\\\$`]|\\\\.)*\"))(\\s|[;&|)<>]|$)")

// Only modules that cannot run their input are dropped, so runsCode finds any other import.
const readerModule = `(?:base64|collections|csv|datetime|html|itertools|json|math|operator|pprint|re|statistics|string|sys|textwrap|time)`
const readerName = readerModule + `(?:\s+as\s+\w+)?`

var readerImport = regexp.MustCompile(`\b(?:from\s+` + readerModule + `\s+import\b|import\s+` + readerName + `(?:\s*,\s*` + readerName + `)*\s*(?:[;\n'"]|$))`)
var quotedWord = regexp.MustCompile(`\\?["'][\w-]+\\?["']`)
var runsCode = regexp.MustCompile(`\b(?:import|exec|eval|breakpoint|__import__)\b`)

const makesTemporary = `\$\(mktemp(?:[ \t]+(?:[\w./+-]+|"[\w./+-]+"))*\)`
const scratchRoot = `(?:/private)?/tmp/claude-\d+/[\w-]+/[\w-]+/scratchpad`
const belowScratch = `(?:/\.?\w[\w.-]*)*`
const scratchFile = `(?:\$\w+|\$\{\w+\}|` + scratchRoot + `)` + belowScratch
const scratchTarget = scratchFile + `|"` + scratchFile + `"|'` + scratchRoot + belowScratch + `'`

var leadingAssignment = regexp.MustCompile("^\\s*(?:export\\s+)?([A-Za-z_]\\w*)=([^\\s;&|()<>\"'`$\\\\]*|\"[^\"`$\\\\]*\"|'[^']*')[ \\t]*(?:;|\\n|&&)\\s*")
var scratchPath = regexp.MustCompile(`^` + scratchRoot + belowScratch + `$`)
var scratchpad = regexp.MustCompile(`^` + scratchRoot + `(?:/|$)`)

// Groups: the command, then its targets. A command given more targets at run time, as by xargs, does not match.
var scratchDelete = regexp.MustCompile(`(?:^|[;&|\n]\s*)(rm(?:\s+-[a-zA-Z]+)*)((?:[ \t]+(?:` + scratchTarget + `))+)[ \t]*(?:2>/dev/null[ \t]*)?(?:[;&|)\n]|$)`)

// The beginning of a command includes shell keywords, assignments, redirections,
// wrappers and command strings passed to an interpreter.
const commandStart = "(?:^|[\\n;&|(`{!]|\\$\\(|(?:^|[\\s;|])\\(?[^\\s()]*\\)|\\b(?:ba|z|da|k)?sh\\s+(?:-\\w+\\s+)*-\\w*c\\s*['\\\"]?|\\beval\\s*['\\\"]?)\\s*(?:(?:if|elif|while|until|then|do|else)\\s+)*(?:(?:\\w+=(?:'[^']*'|\\\"[^\\\"]*\\\"|[^\\s;&|]*)|(?:\\d*|\\{[A-Za-z_]\\w*\\})(?:&>>?|<<<?|>>|<&|>&|<>|>\\||[<>])\\s*(?:'[^']*'|\\\"[^\\\"]*\\\"|\\$\\([^()]*\\)|`[^`]*`|\\\\.|[^\\s;&|<>()'\\\"`\\\\])+)\\s+)*"
const gitName = `['\"]?(?:\S*/)?git\b['\"]?`
const gitGlobals = `(?:\s+(?:-[cC]\s+(?:'[^']*'|\"[^\"]*\"|\S+)|--(?:git-dir|work-tree|namespace|exec-path|attr-source|super-prefix|config-env)\s+(?:'[^']*'|\"[^\"]*\"|\S+)|-\S+))*`
const commandPosition = "(?:" + commandStart + `|\b(?:then|do|else|time|xargs|exec)\s+)(?:(?:sudo|env|command|nice|nohup|time|timeout|stdbuf|noglob|builtin|exec|xargs)\b[^\n;&|]*?\s)?`

var deletes = regexp.MustCompile(commandStart + "(?:(?:sudo|nice|xargs)\\s+(?:-\\S+\\s+(?:[^-\\s]\\S*\\s+)?)*?|env\\s+(?:-\\S+\\s+|\\w+=\\S*\\s+)*|command\\s+(?:-p\\s+)?(?:--\\s+)?|(?:builtin|exec|nohup|time|stdbuf|noglob)\\s+(?:-\\S+\\s+)*|timeout\\s+(?:-[sk]\\s+\\S+\\s+|-\\S+\\s+)*\\S+\\s+)*['\\\"\\\\]?(?:\\S*/)?(?:rm|rmdir|unlink)['\\\"]?(?:\\s|$|[;&|)'\\\"`])")
var gitOperation = regexp.MustCompile("(?i)" + commandPosition + gitName + gitGlobals + `\s+(clean|reset|checkout|restore|branch|worktree)\b([^\n;&|]*)`)
var dryClean = regexp.MustCompile(`(?i)\s-(?:[a-z]*n|-dry-run\b)`)
var hard = regexp.MustCompile(`(?i)\s--hard\b`)
var relocate = regexp.MustCompile(`\s(?:-C\b|-c\b|--git-dir\b|--work-tree\b)`)
var checkout = regexp.MustCompile(`\s--\s`)
var indirect = regexp.MustCompile(`(?i)\b(?:xargs|cd|pushd|parallel)\b|-exec\b|\bGIT_(?:DIR|WORK_TREE|COMMON_DIR|INDEX_FILE)\b|\$\(|` + "`" + `|<\(`)
var pathspecFile = regexp.MustCompile(`\s--pathspec-(?:from-file|file-nul)\b`)
var staged = regexp.MustCompile(`(?i)\s--staged\b`)
var worktree = regexp.MustCompile(`\s(?:--worktree\b|-[A-Za-z]*W)`)
var deleteBranch = regexp.MustCompile(`\s-D\b`)
var removeBranch = regexp.MustCompile(`(?i)\s(?:-d\b|--delete\b)`)
var force = regexp.MustCompile(`(?i)\s(?:-f\b|--force\b)`)
var removeWorktree = regexp.MustCompile(`(?i)^\s+remove\b`)
