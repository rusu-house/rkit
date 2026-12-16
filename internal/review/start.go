package review

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"rkit/internal/args"
	"rkit/internal/config"
	"rkit/internal/core"
	"rkit/internal/origin"
	"slices"
	"strings"
	"time"
)

type diff struct{ cwd, branch, head, base, fork, target string }

func diffRange(a args.Args, detached bool) (d diff, err error) {
	path := core.RealPath(a.Default("--cwd", "."))
	if _, e := os.Stat(path); e != nil {
		return d, refuse("Review path not found: %s", path)
	}
	root, e := git(path, "rev-parse", "--show-toplevel")
	if e != nil {
		return d, refuse("Cannot review %s outside a Git worktree: %s", path, e)
	}
	d.cwd = strings.TrimSpace(string(root))
	d.branch = value(d.cwd, "branch", "--show-current")
	if d.branch == "" && !detached {
		return d, refuse("Detached HEAD. Check out a branch to start review.")
	}
	d.head = value(d.cwd, "rev-parse", "HEAD")
	d.base = a.Get("--base")
	if d.base == "" {
		d.base = baseRef(d.cwd, "")
	}
	d.target = value(d.cwd, "rev-parse", "--verify", "--end-of-options", d.base+"^{commit}")
	if d.base != "" && d.target != "" {
		d.fork = value(d.cwd, "merge-base", d.target, d.head)
	}
	if d.fork == "" {
		base := d.base
		if base == "" {
			base = "unspecified"
		}
		return d, refuse("No common ancestor between base (%s) and HEAD. Specify --base.", base)
	}
	if d.fork == d.head {
		return d, refuse("Nothing to review. HEAD is already in %s.", d.base)
	}
	return d, nil
}

func coordinator(explicit string) (string, error) {
	pane, err := origin.SessionPane()
	if err != nil {
		return "", err
	}
	if pane != "" && explicit != "" && explicit != pane {
		return "", refuse("Coordinator does not match this session's origin")
	}
	if pane == "" {
		pane = explicit
	}
	if pane == "" {
		pane = os.Getenv("HERDR_PANE_ID")
	}
	if _, err := exec.LookPath("herdr"); pane == "" || err != nil {
		return "", refuse("Verify the Herdr coordinator pane. Request independent review from all configured reviewers.")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, e := exec.CommandContext(ctx, "herdr", "pane", "get", pane).Output()
	raw, _ := core.DecodeJSON(out)
	if e != nil || core.Obj(core.Obj(core.Obj(raw)["result"])["pane"])["pane_id"] != pane {
		return "", refuse("Cannot verify coordinator pane %s. Check connectivity and pass its current ID via --coordinator-pane.", pane)
	}
	return pane, nil
}

type request struct {
	external, native bool
	diff
	human                              object
	root, pane, session, over, context string
	forkChecks                         string
	team                               []object
	focus                              []string
}

func callerError(err error) error {
	return errors.New(strings.TrimSpace(core.Sanitize(err.Error(), 1500)))
}

func start(a args.Args) error {
	req, err := newRequest(a)
	if err != nil {
		return err
	}
	self := !a.Has("--reviewer") && !a.Has("--full") && DocumentsOnly(req.cwd, req.fork, req.head)
	if req.focus != nil || !self {
		if err := req.pickTeam(a); err != nil {
			return err
		}
	}
	if self {
		core.PrintJSON(object{"review": "self-check", "base_sha": req.fork, "head": req.head, "human_review": req.human, "target": req.target, "message": "Docs-only diff passed. Check the text."}, false)
		return nil
	}
	req.root = Ledger(Repository(req.cwd, "", req.branch))
	if req.root == "" {
		return refuse("Cannot start review without a GitHub remote")
	}
	req.over = strings.TrimSpace(a.Get("--over-limit"))
	if req.over == "" {
		if prev, done := counted(req.root, req.cwd, req.branch, req.head); done >= reviewLimit {
			return prev.limit(done)
		}
	}
	req.external = req.native || a.Has("--external")
	if req.external && a.Has("--coordinator-pane") {
		return refuse("--external conflicts with --coordinator-pane")
	}
	if !req.external {
		req.pane, err = coordinator(a.Get("--coordinator-pane"))
		if err != nil {
			return err
		}
	}
	req.session = origin.CallerSession()
	parent, err := req.create()
	if err != nil {
		return err
	}
	return req.launch(parent)
}

func newRequest(a args.Args) (request, error) {
	var req request
	if a.Has("--herdr") && (a.Has("--native") || a.Has("--external")) {
		return req, refuse("Choose one review mode: --herdr, --external or --native")
	}
	req.native = a.Has("--native") || !a.Has("--herdr") && !a.Has("--external") && !a.Has("--coordinator-pane")
	if req.native {
		if a.Has("--external") || a.Has("--coordinator-pane") {
			return req, refuse("--native conflicts with --external and --coordinator-pane")
		}
		if err := nativeCoordinator(); err != nil {
			return req, err
		}
	}
	if a.Has("--focus") {
		for _, s := range strings.Split(a.Get("--focus"), ",") {
			focus := strings.TrimSpace(s)
			if focus != "read" && focus != "run" {
				return req, refuse("--focus must be read or run, got %q", focus)
			}
			req.focus = append(req.focus, focus)
		}
	}
	var err error
	if a.Has("--context") {
		req.context, err = core.ReadText(a.Get("--context"))
		if err != nil {
			return req, err
		}
	}
	req.diff, err = diffRange(a, false)
	if err != nil {
		return req, err
	}
	if len(a.Values["--reviewer"]) > 1 {
		return req, refuse("Specify --reviewer once or use --full for all reviewers")
	}
	if a.Has("--reviewer") && a.Has("--full") {
		return req, refuse("--full conflicts with --reviewer")
	}
	req.human, err = Assess(req.cwd, req.target, req.head)
	return req, err
}

func (q *request) pickTeam(a args.Args) error {
	var err error
	if !a.Has("--reviewer") && !a.Has("--full") && q.focus == nil && q.native {
		q.team, err = selectTeam(q.diff, q.human)
	} else {
		q.team, err = config.ReviewTeam(a.Values["--reviewer"], q.human["required"] == false)
	}
	if err != nil {
		return callerError(err)
	}
	if q.focus == nil {
		for range q.team {
			q.focus = append(q.focus, "read")
		}
	}
	if len(q.focus) != len(q.team) {
		return refuse("Received %d focus values for %d reviewers. Pass one comma-separated value per reviewer in order.", len(q.focus), len(q.team))
	}
	return nil
}

// An unfinished review of this exact range keeps every requested seat,
// including duplicate products with distinct models or effort settings.
func (q request) checkPending() error {
	for _, prev := range branchReviews(q.root, q.branch) {
		if prev.trigger["head"] != q.head || prev.trigger["base_sha"] != q.fork || read(prev.dir, "status.json")["state"] == "completed" {
			continue
		}
		slots, explicit := prev.trigger["reviewer_slots"]
		if !explicit {
			slots = prev.trigger["reviewers"]
		}
		available := slices.Clone(q.team)
		for _, seat := range core.Array(slots) {
			route := core.Obj(core.Obj(seat)["routing"])
			kind := seat
			if explicit {
				kind = route["kind"]
			}
			model, hasModel := route["model"]
			effort, hasEffort := route["effort"].(string)
			i := slices.IndexFunc(available, func(candidate object) bool {
				return reflect.DeepEqual(candidate["kind"], kind) && (!hasModel || reflect.DeepEqual(candidate["model"], model)) && (!hasEffort || candidate["effort"] == effort)
			})
			if i < 0 {
				name := core.Str(kind)
				if s, ok := model.(string); ok {
					name += " (" + s + ")"
				}
				return refuse("Unfinished review of this diff. For %s, include all original %s reviewers at the same reasoning effort.", prev.dir, name)
			}
			available[i] = available[len(available)-1]
			available = available[:len(available)-1]
		}
	}
	return nil
}

func (q request) create() (string, error) {
	if err := core.PrivateDir(q.root); err != nil {
		return "", err
	}
	lock, err := core.Lock(filepath.Join(q.root, ".review-start.lock"), true)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	if err := q.checkPending(); err != nil {
		return "", err
	}
	return q.parent()
}

func diffCommand(from, to string) string {
	return fmt.Sprintf("git diff %s..%s", core.Clip(from, 12), core.Clip(to, 12))
}
