package pr

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"rkit/internal/args"
	"rkit/internal/core"
)

type state struct {
	Head        any         `json:"head"`
	FirstSeen   float64     `json:"first_seen"`
	Stable      int         `json:"stable"`
	StableSince float64     `json:"stable_since"`
	Signature   [][3]string `json:"signature"`
	Reported    [][2]any    `json:"reported_threads"`
	Observed    bool        `json:"observed_ci,omitempty"`
	Probed      string      `json:"probed_base,omitempty"`
}

// Preserve the floating point representation used in persisted watch records.
func seconds(n float64) json.Number {
	if x := math.Abs(n); x >= 1e16 || x > 0 && x < 1e-5 {
		s := strconv.FormatFloat(n, 'e', -1, 64)
		return json.Number(strings.Replace(s, "e-0", "e-", 1))
	}
	s := strconv.FormatFloat(n, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return json.Number(s)
}

func (s state) record() object {
	v := object{"head": s.Head, "first_seen": seconds(s.FirstSeen), "stable": s.Stable, "stable_since": seconds(s.StableSince), "signature": s.Signature, "reported_threads": s.Reported}
	if s.Observed {
		v["observed_ci"] = true
	}
	if s.Probed != "" {
		v["probed_base"] = s.Probed
	}
	return v
}

type watcher struct {
	pull
	state                                                        state
	dir                                                          string
	native                                                       bool
	timeout, interval, stableSeconds, noChecksAfter, reviewGrace float64
	stablePolls, maxErrors, mergeWaits                           int
}

func newWatcher(p pull, opts args.Args) (*watcher, error) {
	w := &watcher{pull: p}
	root := opts.Default("--run-dir", os.Getenv("RKIT_RUN_DIR"))
	if root != "" {
		w.dir = filepath.Join(root, "pr-watch")
		data, _ := os.ReadFile(filepath.Join(w.dir, "state.json"))
		var profiles map[string]json.RawMessage
		var saved state
		if json.Unmarshal(data, &profiles) == nil && json.Unmarshal(profiles[p.url], &saved) == nil {
			w.state = saved
		}
	}
	if w.state.Reported == nil {
		w.state.Reported = [][2]any{}
	}
	if w.state.Signature == nil {
		w.state.Signature = [][3]string{}
	}
	bad := errors.New("Use --timeout > 0, nonnegative --interval and --stable-seconds, and finite --no-checks-after and --review-grace")
	for _, field := range []struct {
		name, def string
		out       *float64
	}{
		{"--timeout", "540", &w.timeout}, {"--interval", "30", &w.interval}, {"--stable-seconds", "60", &w.stableSeconds},
		{"--no-checks-after", "300", &w.noChecksAfter}, {"--review-grace", "600", &w.reviewGrace},
	} {
		text := opts.Default(field.name, field.def)
		n, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, fmt.Errorf("%s requires a number, got %s", field.name, text)
		}
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, bad
		}
		*field.out = n
	}
	for _, field := range []struct {
		name, def string
		out       *int
	}{{"--stable-polls", "3", &w.stablePolls}, {"--max-errors", "5", &w.maxErrors}} {
		text := opts.Default(field.name, field.def)
		n, err := strconv.Atoi(text)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("%s requires a positive integer, got %s", field.name, text)
		}
		*field.out = n
	}
	if w.timeout <= 0 || w.interval < 0 || w.stableSeconds < 0 {
		return nil, bad
	}
	return w, nil
}
func (w *watcher) save() error {
	if w.dir == "" {
		return nil
	}
	if err := os.MkdirAll(w.dir, 0777); err != nil {
		return err
	}
	lock, err := core.Lock(filepath.Join(w.dir, ".state.lock"), true)
	if err != nil {
		return err
	}
	defer lock.Close()
	path := filepath.Join(w.dir, "state.json")
	saved, _ := core.Object(path)
	if saved == nil {
		saved = object{}
	}
	saved[w.url] = w.state.record()
	return core.AtomicJSON(path, saved)
}

func (w *watcher) event(name string, code int, message string, detail object) (object, error) {
	payload := object{
		"event": name, "exit_code": code, "at": time.Now().UTC().Format(time.RFC3339), "pr_url": w.url, "head_sha": w.state.Head, "message": message,
		"parameters": object{"timeout": seconds(w.timeout), "interval": seconds(w.interval), "stable_polls": w.stablePolls, "stable_seconds": seconds(w.stableSeconds), "no_checks_after": seconds(w.noChecksAfter), "review_grace": seconds(w.reviewGrace)},
	}
	maps.Copy(payload, detail)
	payload["assessment"] = assessment(payload)
	if w.dir != "" {
		if err := os.MkdirAll(w.dir, 0777); err != nil {
			return nil, err
		}
		if err := core.AppendJSON(filepath.Join(w.dir, "events.jsonl"), payload, 0666); err != nil {
			return nil, err
		}
		if err := core.AtomicJSON(filepath.Join(w.dir, "latest.json"), payload); err != nil {
			return nil, err
		}
	}
	// A native poller acknowledges intermediate events after inbox delivery.
	if !w.native || name != "unreplied-threads" && name != "local-verification" {
		if err := w.save(); err != nil {
			return nil, err
		}
	}
	return payload, nil
}

func (w *watcher) observe() (object, error) {
	now := func() float64 { return float64(time.Now().UnixMicro()) / 1e6 }
	deadline := now() + w.timeout
	consecutive := 0
	for {
		started := now()
		pr, err := w.reviews()
		var checks []object
		if err == nil && pr["state"] == "OPEN" {
			checks, err = w.checks(core.Str(pr["head"]))
		}
		if err != nil {
			consecutive++
			if consecutive >= w.maxErrors {
				return w.event("api-error", 3, fmt.Sprintf("GitHub could not be read %d times in a row", consecutive), object{"error": err.Error()})
			}
			if started >= deadline {
				return w.event("timeout", 13, "timed out while GitHub was failing", object{"error": err.Error()})
			}
			time.Sleep(time.Duration(w.interval * 1e9))
			continue
		}
		consecutive = 0
		event, err := w.poll(pr, checks, started, deadline)
		if err != nil || event != nil {
			return event, err
		}
		if err := w.save(); err != nil {
			return nil, err
		}
		time.Sleep(time.Duration(min(w.interval, max(0, deadline-now())) * 1e9))
	}
}

func reviewBot(check object) bool {
	return strings.EqualFold(strings.TrimSpace(core.Str(check["name"])), "devin review")
}

func (w *watcher) poll(pr object, checks []object, now, deadline float64) (object, error) {
	if pr["head"] != w.state.Head {
		w.state = state{Head: pr["head"], FirstSeen: now, Reported: w.state.Reported, Signature: [][3]string{}}
		w.mergeWaits = 0
	}
	if pr["state"] != "OPEN" {
		return w.event("pr-closed", 14, fmt.Sprintf("the PR is %s; nothing left to watch", pr["state"]), object{"mergeable": pr["mergeable"]})
	}
	var ci, bot, failed []object
	for _, check := range checks {
		if reviewBot(check) {
			bot = append(bot, check)
		} else {
			ci = append(ci, check)
		}
		if check["bucket"] == "fail" || check["bucket"] == "cancel" {
			failed = append(failed, check)
		}
	}
	threads := summarizeThreads(pr, w.state.Reported)
	summary := summarize(ci)
	detail := object{
		"base_sha": pr["base"], "viewer": pr["viewer"], "checks": summary,
		"unreplied_threads": threads.unread, "replied_unresolved_threads": threads.unresolved, "mergeable": pr["mergeable"],
	}
	w.state.Observed = w.state.Observed || len(ci) > 0
	if len(failed) > 0 || len(threads.fresh) > 0 {
		return w.news(detail, threads.fresh, failed)
	}
	terminal := len(ci) > 0 && summary["pending"] == 0
	stableFor := w.track(ci, terminal, now)
	stable := w.state.Stable >= w.stablePolls && stableFor >= w.stableSeconds
	absent := len(ci) == 0 && now-w.state.FirstSeen >= w.noChecksAfter
	review := reviewStatus(bot, pr, w.state.FirstSeen+w.reviewGrace-now)
	detail["review_bot"] = review
	detail["stable_polls_observed"] = w.state.Stable
	detail["stable_seconds_observed"] = int64(stableFor)
	for _, key := range []string{"merge_state", "review_decision", "review_requests"} {
		detail[key] = pr[key]
	}
	if (terminal && stable || absent) && review["settled"] == true {
		return w.conclude(detail, threads, absent, now < deadline)
	}
	if w.dir != "" && !w.state.Observed && pr["can_probe"] == true && len(threads.unread) == 0 && len(threads.unresolved) == 0 && core.Str(pr["base"]) != w.state.Probed {
		w.state.Probed = core.Str(pr["base"])
		if tree := w.manualTree(pr); tree != "" {
			detail["manual_pr_workflows_tree"] = tree
			return w.event("local-verification", 15, "No automatic PR workflow is configured. Verify locally now; continue watching for external checks and reviews.", detail)
		}
	}
	if now >= deadline {
		return w.event("timeout", 13, "nothing decisive yet; run the same command again", detail)
	}
	return nil, nil
}
func (w *watcher) news(detail object, fresh [][2]any, failed []object) (object, error) {
	ids := make([]any, 0, len(fresh))
	for _, key := range fresh {
		ids = append(ids, key[0])
	}
	detail["new_thread_ids"] = ids
	if len(failed) > 0 {
		core.Obj(detail["checks"])["failed"] = summarize(failed)["failed"]
		return w.event("ci-failed", 10, fmt.Sprintf("%d check(s) failed", len(failed)), detail)
	}
	keys := append(w.state.Reported, fresh...)
	slices.SortFunc(keys, func(a, b [2]any) int { return strings.Compare(core.Compact(a), core.Compact(b)) })
	w.state.Reported = slices.CompactFunc(keys, func(a, b [2]any) bool { return core.Compact(a) == core.Compact(b) })
	return w.event("unreplied-threads", 11, fmt.Sprintf("%d new unreplied review thread(s); triage before completing", len(fresh)), detail)
}
func (w *watcher) track(ci []object, terminal bool, now float64) float64 {
	signature := make([][3]string, len(ci))
	for i, c := range ci {
		signature[i] = [3]string{core.Str(c["workflow"]), core.Str(c["name"]), core.Str(c["bucket"])}
	}
	slices.SortFunc(signature, func(a, b [3]string) int { return slices.Compare(a[:], b[:]) })
	s := &w.state
	switch {
	case !terminal:
		s.Stable = 0
		s.StableSince = 0
	case s.Stable > 0 && slices.Equal(signature, s.Signature):
		s.Stable++
	default:
		s.Stable = 1
		s.StableSince = now
	}
	s.Signature = signature
	if s.Stable == 0 {
		return 0
	}
	return now - s.StableSince
}
