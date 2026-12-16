package workertools

import (
	"path/filepath"
	"rkit/internal/shell"
	"strings"
)

const containerDescription = "Runs one command in a fresh container and returns its exit status and the end of its output. The container has no network, so tests that open local ports pass here although the sandbox refuses them. First pack what the command needs, in Bash at the top of your tree: `set -o pipefail; find . \\( -name .env -o -name '.env.*' -o -name .envrc -o -path ./target \\) -prune -o -print0 | tar -cf {tar} --null --no-recursion -T -` The list leaves out by name the .env files the sandbox keeps from you; add `-o -path ./node_modules` and the like for folders the command does not need. (tar walking the tree by itself stops at the first file it cannot read.) Anything find or tar says it cannot read is also kept from you: the rest is in the archive, and `-o -name` with its name leaves it out. Then pass that file as `archive`; it must be a .tar file you wrote under {folder}. It is unpacked and the command runs at its top. `image` is an image already on this machine (nothing is pulled). `command` is the program and its arguments, one item each, for example [\"go\",\"test\",\"./...\"] or [\"sh\",\"-c\",\"go test ./... 2>&1 | tail -40\"]. Nothing comes back but the output: files the command writes are discarded. {modules} `go mod vendor -o {vendor}` and then `tar -rf {tar} -C {folder} vendor`."
const ghDescription = "Reads {repo} on GitHub with the gh CLI: pull requests, issues, CI runs and logs, releases. `args` is what follows `gh`, one item per argument, for example [\"pr\",\"view\",\"12\",\"--json\",\"title,body,comments\"] or [\"run\",\"view\",\"123\",\"--log-failed\"] or [\"api\",\"repos/{repo}/pulls/12/comments\"]. Commands: {}. The repository is fixed, so leave out --repo. Nothing here writes to GitHub."

func schema(name, description string, properties object, required ...string) object {
	return object{"name": name, "description": description, "inputSchema": object{"type": "object", "properties": properties, "required": required}}
}
func (o offer) tools() []object {
	items := object{"type": "array", "items": object{"type": "string"}}
	tools := []object{}
	if o.gh != "" {
		desc := strings.NewReplacer("{repo}", o.repo, "{}", commandNames()).Replace(ghDescription)
		tools = append(tools, schema("gh_read", desc, object{"args": items}, "args"))
	}
	if o.docker != "" {
		modules := "No Go module cache is mounted. For the modules the command needs, run"
		if o.cache != "" {
			modules = "Go reads the user's module cache. For a module only your own `go` has fetched, run"
		}
		desc := strings.NewReplacer("{folder}", shell.Quote(o.archives), "{tar}", shell.Quote(filepath.Join(o.archives, "tree.tar")), "{vendor}", shell.Quote(filepath.Join(o.archives, "vendor")), "{modules}", modules).Replace(containerDescription)
		tools = append(tools, schema("container_run", desc, object{"image": object{"type": "string"}, "archive": object{"type": "string"}, "command": items, "timeout_seconds": object{"type": "integer", "minimum": 1, "maximum": 840}}, "image", "archive", "command"))
	}
	return tools
}
