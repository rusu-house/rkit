package dispatch

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"rkit/internal/agent"
	"rkit/internal/core"
	"rkit/internal/origin"
	"rkit/internal/run"
	"rkit/internal/worker"
	"strings"
	"time"
)

func presence(kind, id string) string {
	if row, err := herdr(kind, "get", id); err == nil && (core.Truth(row["agent"]) || core.Truth(row["pane"])) {
		return "present"
	}
	res, err := herdr(kind, "list")
	if err != nil {
		return "unknown"
	}
	key := "name"
	if kind == "pane" {
		key = "pane_id"
	}
	state, _ := lookup(core.Array(res[kind+"s"]), key, id)
	return state
}
func (r request) recorded(w object) (string, error) {
	phase, pane := core.Str(w["dispatch_phase"]), core.Str(w["pane_id"])
	if phase == "placement-pending" {
		return "", errors.New("Worker tab creation is unconfirmed. Check existing tabs before resolving the reservation.")
	}
	if !livePhase(w) || pane == "" {
		return "", nil
	}
	switch presence("pane", pane) {
	case "unknown":
		return "", errors.New("Cannot verify the recorded pane in Herdr")
	case "absent":
		return "", nil
	}
	if r.origin != nil {
		id, err := origin.CoordinatorIdentity(pane)
		if err != nil {
			return "", err
		}
		if id["workspace_id"] != r.origin["workspace_id"] {
			return "", errors.New("Saved worker belongs to another workspace")
		}
	}
	existing := presence("agent", core.Str(w["name"]))
	if existing == "unknown" {
		return "", errors.New("Cannot verify worker status in Herdr")
	}
	if existing == "present" && phase == "assigned" {
		return "", fmt.Errorf("%s owns this task. Wait for it to finish or cancel it before reassignment.", core.Str(w["name"]))
	}
	return existing, nil
}

type host struct {
	validateCI     func(dir, repo, target string, worktree bool) error
	ciPrompt       func() (string, error)
	reviewerPrompt bool
	workingReceipt bool
	startup        func(string)
	notify         func(dir, assignment, session, prompt string) object
}

var hosts = agent.Bindings[host]{}

func validateCI(kind any, role, dir, repo, target string, worktree bool) error {
	h, err := hosts.Require(core.Str(kind))
	if err != nil {
		return err
	}
	if role != "ci-manager" || h.validateCI == nil {
		return nil
	}
	return h.validateCI(dir, repo, target, worktree)
}

// Validate the command before saving a route. A resumed assignment keeps
// its original route even if the current settings have changed.
func (r request) prepareWorker(repo string, route, w object) ([]string, int, error) {
	argv, err := worker.WorkerArgs(route, r.dir, repo, w)
	if err != nil {
		return nil, 2, err
	}
	path := filepath.Join(r.dir, "dispatch-routing.json")
	if _, err := os.Stat(path); err != nil {
		if err := core.AtomicJSON(path, route); err != nil {
			return nil, 1, err
		}
	}
	return argv, 0, nil
}

func (r request) assign() (object, int, error) {
	guard, err := claim(r.dir)
	if err != nil {
		return nil, 1, err
	}
	defer guard.Close()
	s, err := r.assignable()
	if err != nil {
		return nil, 1, err
	}
	meta, err := run.Spec(r.dir)
	if err != nil {
		return nil, 1, err
	}
	route, err := r.route(meta, s)
	if err != nil {
		return nil, 2, err
	}
	repo := cmp.Or(core.Str(meta["cwd"]), r.dir)
	target := r.target(repo, route)
	if err := validateCI(route["kind"], r.role, r.dir, repo, target, r.worktree != ""); err != nil {
		return nil, 2, err
	}
	old := core.Obj(s["worker"])
	existing, err := r.recorded(old)
	if err != nil {
		return nil, 1, err
	}
	if existing != "" && unread(old) {
		return r.resume(s, route, repo, target, existing == "present")
	}
	if r.role != "ci-manager" {
		if err := readiness(route, r.role); err != nil {
			rev := core.Int(s["revision"], 0)
			failedStart(r.dir, &rev, r.role+" preflight failed", err)
			return nil, 1, err
		}
	}
	if r.worktree != "" {
		target = r.worktree
	}
	trigger := core.Obj(meta["trigger"])
	private, reserved := r.role == "reviewer" && trigger["private_checkout"] == true, false
	if private {
		if r.cwd != "" || r.worktree != "" {
			return nil, 2, errors.New("Omit --cwd and --worktree. Review copies are created automatically.")
		}
		target, err = reviewCopy(r.dir, repo, trigger)
		if err != nil {
			return nil, 1, err
		}
		defer func() {
			if !reserved {
				os.RemoveAll(filepath.Dir(target))
			}
		}()
	}
	if r.worktree == "" && !core.IsDir(target) {
		return nil, 2, missingDir(target)
	}
	attempt := core.Int(s["attempt"], 0) + 1
	w := r.newWorker(route, target, attempt)
	if private {
		w["private_review_copy"] = true
	}
	argv, code, err := r.prepareWorker(repo, route, w)
	if err != nil {
		return nil, code, err
	}
	env, err := workerEnv(r.dir, w, attempt)
	if err != nil {
		return nil, 1, err
	}
	if err := r.reserve(meta, s, w); err != nil {
		if errors.Is(err, run.ErrRetryLimit) || errors.Is(err, run.ErrCoordinationWorker) {
			return nil, 2, err
		}
		return nil, 1, err
	}
	reserved = true
	if err := r.place(repo, w, env); err != nil {
		return r.unplaced(w, core.Int(s["revision"], 0), err)
	}
	return r.start(w, core.Int(s["revision"], 0), argv, r.role == "ci-manager")
}

func (r request) assignable() (object, error) {
	s, err := run.Status(r.dir)
	if err != nil {
		return nil, err
	}
	if core.Truth(s["followup_request"]) {
		return nil, errors.New("Follow-up pending. Keep the current worker session.")
	}
	if r.Has("--expected-revision") && core.Int(r.Get("--expected-revision"), 0) != core.Int(s["revision"], 0) {
		return nil, ErrRunChanged
	}
	return s, dispatchable(s)
}

func (r request) target(repo string, route object) string {
	switch {
	case r.cwd != "":
		return r.cwd
	case route["cwd_kind"] == "run-dir":
		return r.dir
	}
	return repo
}

func reviewCopy(dir, repo string, trigger object) (string, error) {
	tmp, err := reviewDir(dir)
	if err != nil {
		return "", err
	}
	checkout := filepath.Join(tmp, "checkout")
	if err := ReviewCheckout(repo, checkout, trigger); err != nil {
		os.RemoveAll(tmp)
		return "", err
	}
	return checkout, nil
}

func (r request) unplaced(w object, since int64, cause error) (object, int, error) {
	if core.Truth(w["pane_id"]) {
		return r.failed(w, since, cause)
	}
	identity := object{"coordinator_session": w["coordinator_session"], "herdr_session": w["herdr_session"]}
	_, err := run.Update(r.dir, options{"--actor": {"hook"}, "--state": {"queued"}, "--summary": {r.role + " launch failed before a pane was bound"}, "--next-action": {"inspect the run and dispatch again"}, "--worker-json": {core.Compact(identity)}})
	if err == nil {
		failedStart(r.dir, nil, r.role+" failed to start before pane allocation", cause)
	}
	return nil, 1, cause
}

func (r request) newWorker(route object, cwd string, attempt int64) object {
	assignment := core.Digest(fmt.Sprintf("%s:%d", r.dir, attempt))[:16]
	prefix := cmp.Or(r.Get("--name-prefix"), "wk_"+strings.ReplaceAll(r.role, "-", "_"))
	name := fmt.Sprintf("%s_%s_a%d", prefix, core.Digest(r.dir)[:6], attempt)
	w := object{"name": name, "pane_id": "", "role": r.role, "routing": route, "coordinator_pane": r.coordinator, "coordinator_session": nil, "herdr_session": core.Digest(os.Getenv("HERDR_SOCKET_PATH"))[:12], "dispatch_phase": "reserved", "assignment_id": assignment, "cwd": cwd}
	if session := core.CallerSession(); session != "" {
		w["coordinator_session"] = session
	}
	for _, k := range []string{"kind", "model", "effort", "profile", "write", "brief", "hooks_required"} {
		w[k] = route[k]
	}
	if r.worktree != "" {
		w["worktree"] = r.worktree
	}
	return w
}
func (r request) resume(s, route object, repo, target string, present bool) (object, int, error) {
	w := core.Obj(s["worker"])
	if core.Truth(w["kind"]) && w["kind"] != route["kind"] {
		return nil, 1, fmt.Errorf("Session already assigned to %s. Finish or cancel the attempt before assigning %s.", core.Str(w["kind"]), core.Str(route["kind"]))
	}
	if core.Truth(w["write"]) != core.Truth(route["write"]) {
		return nil, 1, errors.New("Worker write permissions differ. Cancel the session before reassignment.")
	}
	cwd := cmp.Or(core.Str(w["cwd"]), target)
	if err := validateCI(route["kind"], r.role, r.dir, repo, cwd, core.Truth(w["worktree"])); err != nil {
		return nil, 2, err
	}
	w["routing"], w["hooks_required"] = route, route["hooks_required"]
	if brief := r.Get("--brief"); brief != "" {
		w["brief"] = brief
	}
	fresh, err := run.Status(r.dir)
	if err != nil {
		return nil, 1, err
	}
	if err := dispatchable(fresh); err != nil {
		return nil, 1, err
	}
	if fresh["revision"] != s["revision"] || core.Truth(fresh["followup_request"]) {
		return nil, 1, ErrRunChanged
	}
	argv, code, err := r.prepareWorker(repo, route, w)
	if err != nil {
		return nil, code, err
	}
	since := core.Int(s["revision"], 0)
	if present {
		result, err := deliver(r.dir, w, nil, false)
		if err != nil {
			return r.failed(w, since, err)
		}
		return result, 0, nil
	}
	terminal, err := validateTerminal(w)
	if err != nil {
		return r.failed(w, since, err)
	}
	w["terminal_id"] = terminal
	env, err := workerEnv(r.dir, w, max(core.Int(s["attempt"], 0), 1))
	if err != nil {
		return r.failed(w, since, err)
	}
	if err := bind(core.Str(w["pane_id"]), cwd, env); err != nil {
		return r.failed(w, since, err)
	}
	return r.start(w, since, argv, true)
}

// Keep the six-character checkout suffix used by existing run tooling.
// Mkdir is exclusive, so a collision never adopts an existing directory.
func reviewDir(dir string) (string, error) {
	for range 100 {
		var b [4]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		p := filepath.Join(dir, "review-"+base32.StdEncoding.EncodeToString(b[:])[:6])
		if err := os.Mkdir(p, 0700); !os.IsExist(err) {
			return p, err
		}
	}
	return "", os.ErrExist
}

func command(ctx context.Context, cmd *exec.Cmd) (string, error) {
	cmd.WaitDelay = time.Second
	data, err := cmd.Output()
	if ctx.Err() != nil {
		return "", fmt.Errorf("%s timed out", cmd.Args[0])
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		for _, s := range [][]byte{exit.Stderr, data} {
			if msg := strings.TrimSpace(string(s)); msg != "" {
				return "", errors.New(msg)
			}
		}
	}
	return string(data), err
}
