package review

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	assets "rkit"
	"rkit/internal/core"
	"rkit/internal/dispatch"
	"rkit/internal/memory"
	"rkit/internal/run"
	"strings"
	"time"
)

var nonSlug = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func (q request) reserve() (string, error) {
	slug := strings.Trim(nonSlug.ReplaceAllString(q.branch, "-"), "-")
	if slug == "" {
		slug = "branch"
	}
	prefix := "review-" + clip(slug, 40) + "-" + clip(q.head, 7)
	for n := 1; ; n++ {
		id := prefix
		if n > 1 {
			id += fmt.Sprintf("-%d", n)
		}
		err := os.Mkdir(filepath.Join(q.root, id), 0700)
		if err == nil {
			return id, nil
		}
		if !os.IsExist(err) {
			return "", fmt.Errorf("Cannot create review storage: %w", err)
		}
	}
}

func (q request) contextHash() string { return fmt.Sprintf("%x", sha256.Sum256([]byte(q.context))) }

func (q request) trigger() object {
	kinds := make([]string, len(q.team))
	for i, route := range q.team {
		kinds[i] = str(route["kind"])
	}
	return object{"fork_checks": q.forkChecks, "context_sha256": q.contextHash(), "type": "local.review", "private_checkout": true, "branch": q.branch, "base": q.base, "base_sha": q.fork, "head": q.head, "reviewers": kinds, "playbook": "first-review", "target": q.target, "human_review": q.human, "native": q.native}
}
func (q request) init(id, parent, objective, acceptance string, trigger object) error {
	data, err := core.EncodeJSON(trigger, false)
	if err != nil {
		return err
	}
	opts := map[string][]string{"--run-id": {id}, "--kind": {"review"}, "--cwd": {q.cwd}, "--coordinator-pane": {q.pane}, "--session-id": {q.session}, "--trigger-json": {string(data)}, "--objective": {objective}, "--acceptance": {acceptance}}
	if parent == "" {
		opts["--mode"] = []string{"coordination"}
		opts["--max-attempts"] = []string{"1"}
	} else {
		opts["--parent-run-dir"] = []string{parent}
	}
	_, err = run.Init(filepath.Join(q.root, id), opts)
	return err
}

func childID(parent string, i int) string { return fmt.Sprintf("%s-reviewer-%d", parent, i+1) }
func (q request) parent() (string, error) {
	id, err := q.reserve()
	if err != nil {
		return "", err
	}
	slots := make([]object, len(q.team))
	for i, route := range q.team {
		slots[i] = object{"run_id": childID(id, i), "routing": route, "focus": q.focus[i]}
	}
	trigger := q.trigger()
	trigger["reviewer_slots"] = slots
	trigger["repo_id"] = memory.RepositoryKey(q.cwd)
	// Parent creation is serialized under the repository review lock.
	trigger["requested_at"] = time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z")
	if q.external {
		trigger["external"] = true
	}
	if q.over != "" {
		trigger["over_limit"] = core.Sanitize(q.over, 500)
	}
	objective := fmt.Sprintf("%s の %s を %s で独立にレビューし、指摘を統合してから push する", q.branch, diffCommand(q.fork, q.head), strings.Join(trigger["reviewers"].([]string), " / "))
	err = q.init(id, "", objective, "指定したすべてのレビューエージェントの report.md がそろい、指摘ごとに採否と理由が決まっている", trigger)
	if err != nil {
		return "", err
	}
	fmt.Fprintln(os.Stderr, "review run:", filepath.Join(q.root, id))
	return id, nil
}

func playbook(name string) string {
	b, err := assets.Files.ReadFile("shared/skills/code-review/references/" + name + ".md")
	if err != nil {
		panic(err)
	}
	return string(b)
}

func (q request) scope() string {
	diff := diffCommand(q.fork, q.head)
	return fmt.Sprintf("レビュー専用の作業用コピーで `%s`（ブランチ %s、base %s）をレビューする。元の作業ツリーとレビュー対象のソースは変更せず、コピー上で検証する。", diff, q.branch, q.base)
}
func (q request) launch(parent string) error {
	diff := diffCommand(q.fork, q.head)
	scope := q.scope()
	launched := []object{}
	var result error
	for i, route := range q.team {
		id := childID(parent, i)
		dir := filepath.Join(q.root, id)
		entry := object{"run_id": id, "run_dir": dir}
		worker, err := q.launchChild(parent, id, i, scope)
		if err != nil {
			entry["kind"] = route["kind"]
			entry["error"] = core.Sanitize(err.Error(), 300)
			if !q.external {
				entry["retry"] = quote(executable()) + " worker start " + quote(dir) + " --role reviewer"
			}
			result = refusal("")
		} else if q.external {
			for k, v := range worker {
				entry[k] = v
			}
		} else {
			for _, key := range []string{"kind", "model", "effort", "pane_id", "name"} {
				entry[key] = worker[key]
			}
		}
		launched = append(launched, entry)
	}
	if q.native && result == nil {
		result = runReviewers(launched)
	}
	emit(object{"review_run": filepath.Join(q.root, parent), "head": q.head, "target": q.target, "human_review": q.human, "diff": diff, "reviewers": launched}, true)
	return result
}
func (q request) launchChild(parent, id string, i int, scope string) (object, error) {
	dir := filepath.Join(q.root, id)
	if q.native {
		if err := core.PrivateDir(dir); err != nil {
			return nil, err
		}
		lock, err := core.Lock(filepath.Join(dir, ".rereview.lock"), false)
		if err != nil {
			return nil, err
		}
		defer lock.Close()
		// Never replace a live assignment or a received report. A failed initial
		// checkout has no worker ID; retain the partial copy for inspection.
		status := read(dir, "status.json")
		if status != nil && (status["state"] != "queued" || status["worker"] != nil) || regular(filepath.Join(dir, "report.md")) {
			return nil, errors.New("Review slot is already assigned")
		}
		tree := filepath.Join(dir, "checkout")
		if _, err = os.Lstat(tree); err == nil {
			tmp, err := os.MkdirTemp(dir, "interrupted-")
			if err != nil {
				return nil, err
			}
			if err = os.Rename(tree, filepath.Join(tmp, "checkout")); err != nil {
				return nil, err
			}
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	guide := filepath.Join(dir, "artifacts/playbook.md")
	context := filepath.Join(dir, "artifacts/context.md")
	objective := scope + run.Resolve(guide) + " を読み、その手順と報告形式に従う。エージェントの標準のレビュー観点や報告形式と異なる場合は、このファイルを優先する。"
	if q.context != "" {
		objective += " 依頼書は " + run.Resolve(context) + " を読む。"
	}
	trigger := q.trigger()
	trigger["worker_routing"], trigger["focus"] = q.team[i], q.focus[i]
	if q.external {
		trigger["external"] = true
	}
	err := q.init(id, filepath.Join(q.root, parent), objective, "報告の先頭（終了ステータスを 1 行目に書く場合はその次の行）に判定（合格・要修正・判定不能）があり、指摘ごとに ID・重大度・path:line・証拠がある報告", trigger)
	if err != nil {
		return nil, err
	}
	if q.context != "" {
		if err := core.AtomicText(context, []byte(q.context)); err != nil {
			return nil, err
		}
	}
	focus := "コード確認エージェント"
	if q.focus[i] == "run" {
		focus = "動作検証エージェント"
	}
	if err := core.AtomicText(guide, []byte("重点: "+focus+"\n\n"+playbook("first-review"))); err != nil {
		return nil, err
	}
	if q.external {
		target := filepath.Join(dir, "checkout")
		if err := dispatch.ReviewCheckout(q.cwd, target, trigger); err != nil {
			return nil, err
		}
		return externalAssignment(dir, target, q.head, filepath.Join(dir, "run.json"), q.team[i])
	}
	data, err := exec.Command(executable(), "dispatch-worker", "dispatch", dir, "--role", "reviewer", "--coordinator-pane", q.pane).Output()
	if failure, ok := err.(*exec.ExitError); ok {
		msg := strings.TrimSpace(string(failure.Stderr))
		if msg == "" {
			msg = strings.TrimSpace(string(data))
		}
		return nil, errors.New(msg)
	}
	if err != nil {
		return nil, err
	}
	v, err := core.DecodeJSON(data)
	if err != nil {
		return nil, fmt.Errorf("dispatch-worker: %w", err)
	}
	return obj(v), nil
}
