// Package pr monitors pull requests and reconnects durable runs to their owners.
package pr

import (
	"errors"
	"fmt"
	"os"
	"rkit/internal/args"
	"rkit/internal/core"
)

type object = map[string]any

const checkNotes = `Runs the checks in .rkit/verification.json (mode enforce) on the default branch, then each --check.
Without --check, uses git config rkit.check instead. Prints each check and its source, and stops if there are none.`

var PR = args.Topic{Name: "pr", Summary: "Verify, publish and monitor pull requests",
	Notes:   "Requires an authenticated GitHub CLI (gh). Use the full pull request URL.",
	Example: `rkit pr threads "$url" --unreplied`,
	Children: []args.Topic{
		{Name: "ship", Summary: "Run checks and independent review, optionally open or merge a PR",
			Values: "--check --context --title --body-file --timeout --ci-workflow", Switches: "--publish --merge --allow-no-ci",
			Notes: "Run at the root of a trusted, clean feature branch based on origin/main.\n" + checkNotes + `
Starts configured reviewers (may incur charges). Rerun to resume after a failure.
--publish pushes the reviewed commit and opens or reuses a PR. --merge also waits for CI
(default timeout 600 seconds) and merges that commit. Require a successful check from the named GitHub Actions workflow
(--ci-workflow, default ci). --allow-no-ci explicitly permits no CI checks.`,
			Example: "rkit pr ship --publish --merge"},
		{Name: "watch", Summary: "Wait for checks and review activity", Pos: "URL",
			Values:  "--run-dir --timeout --interval --stable-polls --stable-seconds --no-checks-after --review-grace --max-errors",
			Notes:   "Use the full GitHub PR URL and sign in with gh. --timeout must be positive.\n--interval sets the time between checks. --stable-polls and --stable-seconds\ncontrol how long results must stay unchanged. --run-dir saves watcher state.",
			Example: `rkit pr watch "$url" --timeout 300`,
		},
		{Name: "threads", Summary: "List unresolved review threads", Pos: "URL",
			Switches: "--all --unreplied",
			Notes:    "Use --all to include resolved threads or --unreplied for threads awaiting your reply.",
			Example:  `rkit pr threads "$url" --unreplied`,
		},
	}}

var Land = args.Topic{Name: "land", Summary: "Check a reviewed feature worktree and push to main", Pos: "WORKTREE",
	Values: "--check", Switches: "--dry-run",
	Notes:   "Use a clean feature branch with origin configured. --dry-run runs the checks without pushing.\n" + checkNotes,
	Example: "rkit land . --dry-run",
}

func Run(name string, argv []string) int {
	var code int
	var err error
	switch name {
	case "land":
		code, err = landCLI(argv)
	case "pr":
		code, err = pullRequest(argv)
	case "pr-monitor":
		code, err = monitor(argv)
	case "post-pr-created":
		err = post()
	case "session":
		code, err = sessions(argv)
	case "resume-runs":
		code, err = resume(argv, false)
	default:
		code, err = 2, fmt.Errorf("Unknown command: %s", name)
	}
	if err != nil {
		if name == "post-pr-created" {
			err = errors.New(core.Sanitize(err.Error(), 500))
		}
		fmt.Fprintln(os.Stderr, err)
		if code == 0 {
			return 1
		}
	}
	return code
}

// monitor runs in the background processes started by spawn.
func monitor(argv []string) (int, error) {
	if len(argv) == 2 && argv[0] == "follow-push" {
		return 0, followPush(argv[1])
	}
	if len(argv) == 3 && argv[0] == "supervise" {
		return 0, supervise(argv[1], argv[2])
	}
	return 2, errors.New("Usage: rkit pr-monitor supervise DIR PANE | follow-push DIR")
}

func pullRequest(argv []string) (int, error) {
	if len(argv) == 0 {
		fmt.Print(PR.Help(argv))
		return 0, nil
	}
	topic, ok := PR.Child(argv[0])
	if !ok {
		return 2, errors.New("rkit pr watch URL\nrkit pr threads URL [--unreplied]")
	}
	opts, err := topic.Parse(argv[1:])
	if err == nil && argv[0] == "threads" {
		err = opts.Exclusive("--all", "--unreplied")
	}
	if err != nil {
		return 2, err
	}
	if argv[0] == "ship" {
		return 0, ship(opts)
	}
	if len(opts.Pos) != 1 {
		return 2, errors.New("Expected one positional argument")
	}
	p, err := parseURL(opts.Pos[0])
	if err != nil {
		return 2, err
	}
	if argv[0] == "threads" {
		pr, err := p.reviews()
		if err != nil {
			return 3, err
		}
		rows := []object{}
		for _, thread := range pr["threads"].([]object) {
			if opts.Has("--unreplied") && thread["unreplied"] != true || !opts.Has("--all") && thread["is_resolved"] == true {
				continue
			}
			rows = append(rows, thread)
		}
		core.PrintJSON(object{"pr_url": p.url, "viewer": pr["viewer"], "pr_author": pr["author"], "head_sha": pr["head"], "state": pr["state"], "threads": rows}, true)
		return 0, nil
	}
	w, err := newWatcher(p, opts)
	if err != nil {
		return 2, err
	}
	event, err := w.observe()
	if err != nil {
		return 1, err
	}
	core.PrintJSON(event, true)
	return int(core.Int(event["exit_code"], 1)), nil
}
