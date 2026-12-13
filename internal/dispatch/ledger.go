package dispatch

import (
	"ai-harness/internal/core"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func mode() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("AI_HARNESS_LAYOUT"))) {
	case "column":
		return "column"
	case "roles":
		return "roles"
	}
	return "tabs"
}
func ledgerPath(task string) string { return filepath.Join(core.StateRoot(), "layouts", task+".json") }
func taskLock(task string, timeout time.Duration) (*os.File, error) {
	root := filepath.Join(core.StateRoot(), "layouts")
	if err := os.MkdirAll(root, 0777); err != nil {
		return nil, err
	}
	file, err := lock(filepath.Join(root, task+".lock"), timeout)
	if err != nil {
		return nil, fmt.Errorf("Task ledger %s is busy. Retry later.", task)
	}
	return file, nil
}

var safeTask = regexp.MustCompile(`^[a-z0-9-]+$`)

func ledger(task string) object {
	if !safeTask.MatchString(task) {
		return nil
	}
	data, _ := core.Object(ledgerPath(task))
	return data
}
func saveLedger(data object) error {
	task := str(data["task_id"])
	if !safeTask.MatchString(task) {
		return fmt.Errorf("Cannot read task ledger %s", task)
	}
	data["updated_at"] = core.Timestamp()
	return core.AtomicJSON(ledgerPath(task), data)
}
func ledgers() []object {
	entries, _ := os.ReadDir(filepath.Join(core.StateRoot(), "layouts"))
	var result []object
	for _, e := range entries {
		task, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		if data := ledger(task); data["task_id"] == task {
			result = append(result, data)
		}
	}
	return result
}
func newLedger(task string, id object, objective, dir string) object {
	return object{
		"version": 1, "task_id": task, "objective": objective, "run_dir": dir, "workspace_id": id["workspace_id"],
		"created_workspace": false, "coordinator": object{"pane_id": id["pane_id"], "tab_id": id["tab_id"], "terminal_id": id["terminal_id"]},
		"tabs": []any{}, "panes": []any{}, "assignments": []any{}, "created_at": core.Timestamp(),
	}
}

var separator = regexp.MustCompile(`[^a-z0-9]+`)

func ensureLedger(id object) (string, error) {
	terminal := str(id["terminal_id"])
	for _, data := range ledgers() {
		old := obj(data["coordinator"])
		match := old["pane_id"] == id["pane_id"]
		if terminal != "" && str(old["terminal_id"]) != "" {
			match = terminal == old["terminal_id"]
		}
		if !match {
			continue
		}
		task := str(data["task_id"])
		if old["pane_id"] == id["pane_id"] {
			return task, nil
		}
		guard, err := taskLock(task, 30*time.Second)
		if err != nil {
			return "", err
		}
		defer guard.Close()
		if fresh := ledger(task); fresh != nil {
			data = fresh
		}
		owner := obj(data["coordinator"])
		if owner == nil {
			return "", fmt.Errorf("Cannot read task ledger %s", task)
		}
		owner["pane_id"], owner["tab_id"] = id["pane_id"], id["tab_id"]
		return task, saveLedger(data)
	}
	if terminal == "" {
		terminal = str(id["pane_id"])
	}
	task := "adhoc-" + strings.Trim(separator.ReplaceAllString(strings.ToLower(terminal), "-"), "-")
	task = task[:min(len(task), 41)]
	guard, err := taskLock(task, 30*time.Second)
	if err != nil {
		return "", err
	}
	defer guard.Close()
	if ledger(task) == nil {
		return task, saveLedger(newLedger(task, id, "", ""))
	}
	return task, nil
}
func recordTab(data object, id, label string) error {
	if array(data["tabs"]) == nil {
		return fmt.Errorf("Task ledger tabs must be an array")
	}
	data["tabs"] = append(array(data["tabs"]), object{"tab_id": id, "role": label, "label": label, "created_at": core.Timestamp()})
	return nil
}
func record(data object, table, key string, fields object) error {
	rows := array(data[table])
	if rows == nil {
		return fmt.Errorf("Task ledger field %s must be an array", table)
	}
	for _, row := range rows {
		if obj(row)[key] == fields[key] {
			maps.Copy(obj(row), fields)
			obj(row)["updated_at"] = core.Timestamp()
			return nil
		}
	}
	stamp := "created_at"
	if table == "assignments" {
		stamp = "assigned_at"
	}
	fields[stamp] = core.Timestamp()
	data[table] = append(rows, fields)
	return nil
}
