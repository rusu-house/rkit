package dispatch

import (
	"ai-harness/internal/adapter"
	"ai-harness/internal/agents"
	"ai-harness/internal/core"
	"ai-harness/internal/origin"
	"ai-harness/internal/run"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func presence(kind, id string) string {
	if row, err := herdr(kind, "get", id); err == nil && (truth(row["agent"]) || truth(row["pane"])) {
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
	state, _ := lookup(array(res[kind+"s"]), key, id)
	return state
}
func (r request) recorded(w object) (string, error) {
	phase, pane := str(w["dispatch_phase"]), str(w["pane_id"])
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
	existing := presence("agent", str(w["name"]))
	if existing == "unknown" {
		return "", errors.New("Cannot verify worker status in Herdr")
	}
	if existing == "present" && phase == "assigned" {
		return "", fmt.Errorf("%s owns this run. Wait for it to finish or cancel it before reassignment.", str(w["name"]))
	}
	return existing, nil
}

type host struct {
	validateCI     func(dir, repo, target string, worktree bool) error
	ciPrompt       func(exe string, native bool, replace *strings.Replacer) (string, error)
	reviewerPrompt bool
	workingReceipt bool
	startup        func(string)
	notify         func(dir, assignment, session, prompt string) object
}

var hosts = adapter.Bindings[host]{}

func validateCI(kind any, role, dir, repo, target string, worktree bool) error {
	h, err := hosts.Require(str(kind))
	if err != nil {
		return err
	}
	if role != "ci-manager" || h.validateCI == nil {
		return nil
	}
	return h.validateCI(dir, repo, target, worktree)
}

func saveRoute(dir string, route object) error {
	p := filepath.Join(dir, "dispatch-routing.json")
	if _, err := os.Stat(p); err == nil {
		return nil
	}
	return core.AtomicJSON(p, route)
}

func (r request) assign() (object, int, error) {
	guard, err := claim(r.dir)
	if err != nil {
		return nil, 1, err
	}
	defer guard.Close()
	s, err := status(r.dir)
	if err != nil {
		return nil, 1, err
	}
	if truth(s["followup_request"]) {
		return nil, 1, errors.New("Follow-up pending. Keep the current worker session.")
	}
	if r.Has("--expected-revision") && num(r.Get("--expected-revision")) != num(s["revision"]) {
		return nil, 1, ErrRunChanged
	}
	if err := dispatchable(s); err != nil {
		return nil, 1, err
	}
	meta, err := spec(r.dir)
	if err != nil {
		return nil, 1, err
	}
	route, err := r.route(meta, s)
	if err != nil {
		return nil, 2, err
	}
	repo := fallback(meta["cwd"], r.dir)
	target := r.cwd
	if target == "" {
		target = repo
		if route["cwd_kind"] == "run-dir" {
			target = r.dir
		}
	}
	if err := validateCI(route["kind"], r.role, r.dir, repo, target, r.worktree != ""); err != nil {
		return nil, 2, err
	}
	old := obj(s["worker"])
	existing, err := r.recorded(old)
	if err != nil {
		return nil, 1, err
	}
	if existing != "" && unread(old) {
		return r.resume(s, route, repo, target, existing == "present")
	}
	if r.role != "ci-manager" {
		if err := readiness(route, r.role); err != nil {
			rev := num(s["revision"])
			failedStart(r.dir, &rev, r.role+" preflight failed", err)
			return nil, 1, err
		}
	}
	if r.worktree != "" {
		target = r.worktree
	}
	trigger := obj(meta["trigger"])
	private := r.role == "reviewer" && trigger["private_checkout"] == true
	keep := false
	if private {
		if r.cwd != "" || r.worktree != "" {
			return nil, 2, errors.New("Omit --cwd and --worktree. Review copies are created automatically.")
		}
		tmp, err := reviewDir(r.dir)
		if err != nil {
			return nil, 1, err
		}
		defer func() {
			if !keep {
				os.RemoveAll(tmp)
			}
		}()
		target = filepath.Join(tmp, "checkout")
		if err := ReviewCheckout(repo, target, trigger); err != nil {
			return nil, 1, err
		}
	}
	if r.worktree == "" && !folder(target) {
		return nil, 2, missingDir(target)
	}
	attempt := num(s["attempt"]) + 1
	w := r.newWorker(route, target, attempt)
	if private {
		w["private_review_copy"] = true
	}
	argv, err := agents.WorkerArgs(route, r.dir, repo, w)
	if err != nil {
		return nil, 2, err
	}
	if err := saveRoute(r.dir, route); err != nil {
		return nil, 1, err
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
	keep = true
	if err := r.place(repo, w, env); err != nil {
		if !truth(w["pane_id"]) {
			identity := object{"coordinator_session": w["coordinator_session"], "herdr_session": w["herdr_session"]}
			_, e := run.Update(r.dir, options{"--actor": {"hook"}, "--state": {"queued"}, "--summary": {r.role + " launch failed before a pane was bound"}, "--next-action": {"inspect the run and dispatch again"}, "--worker-json": {compact(identity)}})
			if e == nil {
				failedStart(r.dir, nil, r.role+" failed to start before pane allocation", err)
			}
			return nil, 1, err
		}
		return r.failed(w, num(s["revision"]), err)
	}
	return r.start(w, num(s["revision"]), argv, r.role == "ci-manager")
}

func (r request) newWorker(route object, cwd string, attempt int64) object {
	assignment := sha(fmt.Sprintf("%s:%d", r.dir, attempt))[:16]
	prefix := fallback(r.Get("--name-prefix"), "wk_"+strings.ReplaceAll(r.role, "-", "_"))
	name := fmt.Sprintf("%s_%s_a%d", prefix, sha(r.dir)[:6], attempt)
	w := object{"name": name, "pane_id": "", "role": r.role, "routing": route, "coordinator_pane": r.coordinator, "coordinator_session": nil, "herdr_session": sha(os.Getenv("HERDR_SOCKET_PATH"))[:12], "dispatch_phase": "reserved", "assignment_id": assignment, "cwd": cwd}
	if session := origin.CallerSession(); session != "" {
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
	w := obj(s["worker"])
	if truth(w["kind"]) && w["kind"] != route["kind"] {
		return nil, 1, fmt.Errorf("Session already assigned to %s. Finish or cancel the attempt before assigning %s.", str(w["kind"]), str(route["kind"]))
	}
	if truth(w["write"]) != truth(route["write"]) {
		return nil, 1, errors.New("Worker write permissions differ. Cancel the session before reassignment.")
	}
	cwd := fallback(w["cwd"], target)
	if err := validateCI(route["kind"], r.role, r.dir, repo, cwd, truth(w["worktree"])); err != nil {
		return nil, 2, err
	}
	w["routing"], w["hooks_required"] = route, route["hooks_required"]
	if brief := r.Get("--brief"); brief != "" {
		w["brief"] = brief
	}
	fresh, err := status(r.dir)
	if err != nil {
		return nil, 1, err
	}
	if err := dispatchable(fresh); err != nil {
		return nil, 1, err
	}
	if fresh["revision"] != s["revision"] || truth(fresh["followup_request"]) {
		return nil, 1, ErrRunChanged
	}
	argv, err := agents.WorkerArgs(route, r.dir, repo, w)
	if err != nil {
		return nil, 2, err
	}
	if err := saveRoute(r.dir, route); err != nil {
		return nil, 1, err
	}
	since := num(s["revision"])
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
	env, err := workerEnv(r.dir, w, max(num(s["attempt"]), 1))
	if err != nil {
		return r.failed(w, since, err)
	}
	if err := bind(str(w["pane_id"]), cwd, env); err != nil {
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
