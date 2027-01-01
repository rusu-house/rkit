package pr

import (
	"errors"
	"rkit/internal/core"
	"slices"
)

// Keep distinct events and providers separate, even for jobs with the same name.
// This order also determines the order of checks in the CLI output.
type checkKey [5]string

type checkAttempts struct {
	started        string
	dated, undated object
}

func worseCheck(a, b object) object {
	priority := func(v object) int {
		switch v["bucket"] {
		case "fail", "cancel":
			return 4
		case "pending":
			return 3
		case "skipping":
			return 2
		case "pass":
			return 1
		}
		return 0
	}
	if priority(a) >= priority(b) {
		return a
	}
	return b
}

func (j *checkAttempts) add(started string, check object) {
	// Undated reruns can still block the most recent dated success.
	switch {
	case started == "":
		j.undated = worseCheck(j.undated, check)
	case started > j.started:
		j.started = started
		j.dated = check
	case started == j.started:
		j.dated = worseCheck(j.dated, check)
	}
}

func checkBucket(state any) string {
	switch state {
	case "SUCCESS":
		return "pass"
	case "SKIPPED", "NEUTRAL":
		return "skipping"
	case "ERROR", "FAILURE", "TIMED_OUT", "ACTION_REQUIRED":
		return "fail"
	case "CANCELLED":
		return "cancel"
	default:
		return "pending"
	}
}

func recordCheck(jobs map[checkKey]*checkAttempts, node object) error {
	kind := core.Str(node["__typename"])
	run := core.Obj(core.At(node, "checkSuite", "workflowRun"))
	workflow := core.Str(core.At(run, "workflow", "name"))
	var name, state, link, started any
	switch kind {
	case "StatusContext":
		name, state, link, started = node["context"], node["state"], node["targetUrl"], node["createdAt"]
	case "CheckRun":
		name, state, link, started = node["name"], node["status"], node["detailsUrl"], node["startedAt"]
		if state == "COMPLETED" {
			state = node["conclusion"]
		}
	default:
		return errors.New("unknown check context type")
	}
	key := checkKey{kind, core.Str(name), workflow, core.Str(run["event"]), core.Str(core.At(node, "checkSuite", "app", "id"))}
	if jobs[key] == nil {
		jobs[key] = &checkAttempts{}
	}
	jobs[key].add(core.Str(started), object{"name": name, "state": state, "link": link, "workflow": workflow, "bucket": checkBucket(state)})
	return nil
}

func (p pull) checks(head string) ([]object, error) {
	jobs := map[checkKey]*checkAttempts{}
	var cursor pageCursor
	for {
		data, err := p.query(checkQuery, cursor.after, "-f", "sha="+head)
		if err != nil {
			return nil, err
		}
		commit := core.Obj(core.At(data, "repository", "object"))
		if head == "" || commit["oid"] != head {
			return nil, errors.New("could not verify commit for CI checks")
		}
		if rollup, present := commit["statusCheckRollup"]; present && rollup == nil && cursor.after == "" {
			break
		}
		page := core.Obj(core.At(commit, "statusCheckRollup", "contexts"))
		nodes := core.Array(page["nodes"])
		if nodes == nil {
			return nil, errors.New("missing check contexts")
		}
		for _, node := range nodes {
			if err := recordCheck(jobs, core.Obj(node)); err != nil {
				return nil, err
			}
		}
		more, ok := core.At(page, "pageInfo", "hasNextPage").(bool)
		if !ok {
			return nil, errors.New("missing check pagination")
		}
		if !more {
			break
		}
		if !cursor.advance(page) {
			return nil, errors.New("invalid check pagination cursor")
		}
	}
	keys := make([]checkKey, 0, len(jobs))
	for k := range jobs {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b checkKey) int { return slices.Compare(a[:], b[:]) })
	out := make([]object, 0, len(jobs))
	for _, k := range keys {
		j := jobs[k]
		out = append(out, worseCheck(j.dated, j.undated))
	}
	return out, nil
}
