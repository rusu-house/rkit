package dispatch

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"rkit/internal/args"
	"rkit/internal/core"
	"rkit/internal/origin"
	"rkit/internal/run"
)

type receipt struct {
	dir  string
	seen object
}

func wait(argv []string) int {
	topic, _ := Worker.Child("wait")
	o, err := topic.Parse(argv, args.Lenient)
	if err != nil {
		return fail(2, core.Sanitize(err.Error(), 1500))
	}
	value := o.Default("--timeout", "540")
	timeout, err := strconv.ParseUint(strings.TrimPrefix(value, "+"), 10, 64)
	if err != nil {
		return fail(2, core.Sanitize("--timeout must be a nonnegative integer: "+value, 1500))
	}
	if os.Getenv("RKIT_RUN_DIR") != "" {
		return fail(2, "Workers cannot wait for peers. Contact the coordinator via the inbox.")
	}
	SpawnReaper()
	runs, parents, err := waitTargets(o.Pos)
	if err != nil {
		return fail(2, core.Sanitize(err.Error(), 1500))
	}
	if len(runs) == 0 {
		then := "No workers in the specified sessions."
		if len(o.Pos) == 0 {
			then = "No workers found for this conversation. After a restart, use rkit worker wait DIR."
		}
		var session any
		if id := origin.CallerSession(); id != "" {
			session = id
		}
		return emit(object{"reason": "no-runs", "session": session, "then": then}, false)
	}
	result, returned := watchRuns(runs, parents, min(timeout, 3500))
	data, err := core.EncodeJSON(result, false)
	if err != nil {
		return fail(2, err)
	}
	// A broken output pipe must leave all undelivered notices available.
	if _, err = os.Stdout.Write(data); err != nil {
		return fail(2, err)
	}
	for _, r := range returned {
		if err := run.MarkSeen(r.dir, r.seen); err != nil {
			fmt.Fprintf(os.Stderr, "wait: cannot record delivery of %s (%v). The next wait will return it again.\n", r.dir, err)
		}
	}
	return 0
}

func waitTargets(given []string) ([]string, []string, error) {
	var runs, parents []string
	add := func(list *[]string, dir string) {
		if !slices.Contains(*list, dir) {
			*list = append(*list, dir)
		}
	}
	if len(given) == 0 {
		id := origin.CallerSession()
		if id == "" {
			return nil, nil, errors.New("Unknown conversation. Use rkit worker wait DIR.")
		}
		for _, dir := range allRuns() {
			s, _ := run.Status(dir)
			w := core.Obj(s["worker"])
			if w["coordinator_session"] != id || w["role"] == "ci-manager" {
				continue
			}
			add(&runs, dir)
			meta, _ := run.Spec(dir)
			if p, err := run.ParentDir(dir, meta); err == nil && p != "" {
				add(&parents, p)
			}
		}
		return runs, parents, nil
	}
	for _, path := range given {
		dir, err := core.Absolute(path)
		if err != nil {
			return nil, nil, err
		}
		meta, _ := run.Spec(dir)
		if meta["mode"] == "coordination" {
			if s, err := run.Status(dir); err == nil {
				children := core.Obj(s["children"])
				var names []string
				for id := range children {
					names = append(names, id)
				}
				slices.Sort(names)
				for _, id := range names {
					add(&runs, core.Str(core.Obj(children[id])["run_dir"]))
				}
				add(&parents, dir)
				continue
			}
		}
		add(&runs, dir)
	}
	return runs, parents, nil
}

type observed struct {
	dir    string
	status object
	run.Notices
}

func observe(items []observed) []string {
	states := make([]string, len(items))
	if os.Getenv("HERDR_ENV") == "1" || origin.HasSessionBinding() {
		for i, item := range items {
			if w := core.Obj(item.status["worker"]); core.Str(w["name"]) != "" {
				states[i] = stallAgent(w)
			}
		}
	}
	return states
}

func entries(items []observed, states []string, now time.Time) []object {
	result := make([]object, 0, len(items))
	for i, item := range items {
		entry := item.entry(now)
		if states[i] != "" {
			entry["herdr"] = states[i]
		}
		result = append(result, entry)
	}
	return result
}

func watchRuns(runs, parents []string, timeout uint64) (object, []receipt) {
	started := time.Now()
	var last time.Time
	var watched []string
	for {
		now := time.Now()
		var attention, open, active []observed
		var unreadable []object
		finished, running := 0, 0
		for _, dir := range runs {
			s, err := run.ReadStatus(dir)
			if err != nil {
				unreadable = append(unreadable, object{"run_dir": dir, "error": err.Error()})
				continue
			}
			item := observed{dir, s, run.Inspect(s)}
			if item.Own != nil {
				_ = run.MarkSeen(dir, item.Own)
			}
			if item.Active {
				running++
			}
			switch {
			case item.News:
				attention = append(attention, item)
			case item.Open:
				open = append(open, item)
			case item.Active:
				active = append(active, item)
			default:
				finished++
			}
		}
		// Herdr may still see work after a run blocks. Cache only while
		// the ledger is quiet, and never infer idleness from a failed lookup.
		if len(attention) == 0 && running == 0 && len(open) > 0 {
			if time.Since(last) >= 20*time.Second || len(watched) != len(open) {
				last = time.Now()
				watched = observe(open)
			}
		} else {
			watched = nil
		}
		waited := uint64(time.Since(started) / time.Second)
		var lagging []object
		var stalled []receipt
		for _, dir := range parents {
			if entry, seen := parentNews(dir); entry != nil {
				lagging = append(lagging, entry)
				stalled = append(stalled, receipt{dir, seen})
			}
		}
		var reason, then string
		switch {
		case len(attention)+len(lagging) > 0:
			reason, then = "attention", "Handle every entry under attention with its next commands, then run wait again."
		case running == 0 && !slices.Contains(watched, "working") && !slices.Contains(watched, "unknown"):
			reason, then = "idle", "No worker is running. Resolve what is listed under open, or finish."
		case waited >= timeout:
			reason, then = "timeout", "Workers are still running. Check the ones that have been quiet, then run wait again."
		default:
			time.Sleep(2 * time.Second)
			continue
		}
		more := max(0, len(attention)-run.NoticeLimit)
		attention = attention[:len(attention)-more]
		var returned []receipt
		for _, item := range attention {
			returned = append(returned, receipt{item.dir, item.Seen})
			more += item.More
		}
		if watched == nil {
			watched = observe(open)
		}
		result := object{
			"reason": reason, "waited_seconds": waited, "then": then,
			"attention": append(entries(attention, observe(attention), now), lagging...),
			"open":      entries(open, watched, now), "active": entries(active, observe(active), now), "finished": finished,
		}
		if more > 0 {
			result["more"] = more
		}
		if len(unreadable) > 0 {
			result["unreadable"] = unreadable
		}
		return result, append(returned, stalled...)
	}
}
