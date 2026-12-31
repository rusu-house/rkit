package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"rkit/internal/core"
	"strings"
	"time"
)

// PanesLockPath coordinates placement across all ledgers.
func PanesLockPath(dir string) string {
	return filepath.Join(filepath.Dir(filepath.Dir(dir)), ".panes.lock")
}

// DispatchLockPath protects the assignment for a single session.
func DispatchLockPath(dir string) string { return filepath.Join(dir, ".dispatch.lock") }

// TryLockContext reserves placement and dispatch without waiting. Take
// the session state lock last and drop it before releasing these locks.
func TryLockContext(dir string) (unlock func(), err error) {
	panes, err := core.Lock(PanesLockPath(dir), false)
	if err != nil {
		return nil, err
	}
	assignment, err := core.Lock(DispatchLockPath(dir), false)
	if err != nil {
		panes.Close()
		return nil, err
	}
	return func() {
		assignment.Close()
		panes.Close()
	}, nil
}

func ContextIdentity(s object) (object, error) {
	invalid := errors.New("Cannot verify current worker identity")
	w, identity := core.Obj(s["worker"]), object{}
	for _, k := range []string{"name", "kind", "pane_id", "assignment_id", "coordinator_pane"} {
		if !core.Truth(w[k]) {
			return nil, invalid
		}
		identity[k] = w[k]
	}
	a, _ := s["attempt"].(json.Number)
	r, _ := s["revision"].(json.Number)
	if _, err := r.Int64(); err != nil || core.Int(a, 0) < 1 {
		return nil, invalid
	}
	id := w["terminal_id"]
	if !core.Truth(id) {
		id = core.Obj(w["preview_binding"])["terminal_id"]
	}
	if core.Str(id) != "" {
		identity["terminal_id"] = id
	}
	return object{"attempt": s["attempt"], "worker": identity, "worker_session": s["worker_session"]}, nil
}

var prURL = regexp.MustCompile(`^https://github\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/pull/[1-9][0-9]*$`)

func release(dir string, o options) (object, error) {
	dir = core.RealPath(core.ExpandHome(dir))
	before, err := Status(dir)
	if err != nil {
		return nil, err
	}
	identity, err := ContextIdentity(before)
	if err != nil {
		return nil, err
	}
	if before["state"] != "completed" || rev(before) != o.number("--expected-revision", 0) || core.Obj(before["worker"])["assignment_id"] != o.text("--expected-assignment") {
		return nil, errors.New("Completion state, revision, or assignment changed")
	}
	reason, url := o.text("--reason"), o.text("--pr-url")
	if (strings.TrimSpace(reason) == "") == (url == "") {
		return nil, errors.New("Specify either a release reason or a PR URL")
	}
	var evidence any
	if url != "" {
		if !prURL.MatchString(url) {
			return nil, errors.New("Provide an explicit GitHub PR URL")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		command := exec.CommandContext(ctx, "gh", "pr", "view", url, "--json", "url,state")
		command.WaitDelay = time.Second
		data, e := command.Output()
		evidence, err = core.DecodeJSON(data)
		state := core.Obj(evidence)["state"]
		if e != nil || err != nil || core.Obj(evidence)["url"] != url || (state != "MERGED" && state != "CLOSED") {
			return nil, errors.New("Cannot verify PR closure. Context retained.")
		}
		reason = fmt.Sprintf("PR %v: %s", state, url)
	}
	unlock, err := TryLockContext(dir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	s, guard, err := LockStatus(dir)
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	r, err := Spec(dir)
	if err != nil {
		return nil, err
	}
	if mode(r) != "execution" || !Unchanged(before, s) {
		return nil, errors.New("Session changed during verification. Context retained.")
	}
	s["revision"] = rev(s) + 1
	released := object{"version": 1, "revision": rev(s), "identity": identity, "reason": clean(reason), "released_at": core.Timestamp(), "actor": "coordinator", "pr": evidence}
	s["context_release"] = released
	if err := save(dir, s); err != nil {
		return nil, err
	}
	if err := progress(dir, s, display{}); err != nil {
		return nil, err
	}
	return s, event(dir, "worker.context_released", "coordinator", released)
}

// Unchanged ignores observations that do not change the assignment or work.
func Unchanged(before, after object) bool {
	work := func(s object) object {
		fields := maps.Clone(s)
		delete(fields, "stalled")
		delete(fields, "coordinator_seen")
		return fields
	}
	return reflect.DeepEqual(work(before), work(after))
}
