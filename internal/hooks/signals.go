package hooks

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"rkit/internal/adapter"
	"rkit/internal/core"
	"rkit/internal/memory"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const noHome = "HOME is unset. Set it to an absolute path."

func learnDir() (string, error) {
	home := os.Getenv("HOME")
	if home == "" {
		return "", errors.New(noHome)
	}
	target := adapter.HookHost()
	if target.Learnings == nil {
		return "", errors.New("Missing learning ledger path")
	}
	return target.Learnings(home), nil
}

var hexToken = regexp.MustCompile(`\b[A-Fa-f0-9]{32,}\b`)

func capture(name string, event object) error {
	v := object{"ts": core.Timestamp(), "session": str(event["session_id"]), "cwd": str(event["cwd"])}
	if name == "capture-correction" {
		prompt := str(event["prompt"])
		cat := correction(prompt)
		if cat == "" {
			return nil
		}
		v["type"], v["trigger"], v["category"] = "user-correction-signal", "user-correction", cat
		v["excerpt"] = clip(hexToken.ReplaceAllString(core.Redact(prompt), "[REDACTED_HEX]"), 400)
	} else {
		cmd := str(obj(event["tool_input"])["command"])
		out := strings.TrimSpace(responseText(event))
		cat, detail := failure(cmd, out)
		if cat == "" {
			return nil
		}
		v["type"], v["trigger"], v["category"] = "command-failure-signal", "test-failure", cat
		v["detail"] = clip(core.Redact(detail), 300)
		v["command"] = clip(core.Redact(cmd), 300)
		v["output_tail"] = clipTail(core.Redact(out), 300)
	}
	dir, err := learnDir()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0777); err != nil {
		return err
	}
	cwd := str(event["cwd"])
	v["repo_id"] = memory.RepositoryKey(cwd)
	return core.AppendJSON(filepath.Join(dir, "signals.jsonl"), v, 0666)
}

func rows(path string) ([]object, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []object
	r := bufio.NewReader(f)
	for {
		line, e := r.ReadBytes('\n')
		if v, err := core.DecodeJSON(line); err == nil {
			out = append(out, obj(v))
		}
		if e != nil {
			if !errors.Is(e, io.EOF) {
				return nil, e
			}
			break
		}
	}
	return out, nil
}
func recent(v object, days int) bool {
	ts := str(v["ts"])
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		t, err = time.Parse(time.RFC3339Nano, ts+"Z")
	}
	return err == nil && !t.Before(time.Now().UTC().AddDate(0, 0, -days))
}
func reclassify(v object) string {
	switch v["type"] {
	case "user-correction-signal":
		if cat := correction(str(v["excerpt"])); cat != "" {
			return "correction:" + cat
		}
	case "command-failure-signal":
		cat, _ := failure(str(v["command"]), str(v["output_tail"]))
		return cat
	}
	return ""
}
func counts(m map[string]int, sep string, limit int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { a, b := keys[i], keys[j]; return m[a] > m[b] || m[a] == m[b] && a < b })
	if limit > 0 && len(keys) > limit {
		keys = keys[:limit]
	}
	for i, k := range keys {
		keys[i] = fmt.Sprintf("%s %d", k, m[k])
	}
	return strings.Join(keys, sep)
}
func reclassifyFile(args []string) (int, error) {
	if slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		fmt.Println("usage: signals-reclassify [FILE] [--days N] [--show kept|noise|all]")
		return 0, nil
	}
	dir, err := learnDir()
	if err != nil {
		return 2, err
	}
	path := filepath.Join(dir, "signals.jsonl")
	days, show := 0, ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "--days":
			i++
			if i >= len(args) {
				return 2, errors.New("Missing value for --days")
			}
			days, err = strconv.Atoi(args[i])
			if err != nil {
				return 2, fmt.Errorf("--days requires an integer, got %s", args[i])
			}
		case "--show":
			i++
			if i >= len(args) || !slices.Contains([]string{"kept", "noise", "all"}, args[i]) {
				return 2, errors.New("--show must be kept, noise, or all")
			}
			show = args[i]
		default:
			if strings.HasPrefix(a, "-") {
				return 2, fmt.Errorf("Unknown option: %s", a)
			}
			path = a
		}
	}
	if !regular(path) {
		return 1, fmt.Errorf("Signal file not found: %s", path)
	}
	events, err := rows(path)
	if err != nil {
		return 2, err
	}
	before, after := map[string]int{}, map[string]int{}
	total, kept := 0, 0
	for _, v := range events {
		if days > 0 && !recent(v, days) {
			continue
		}
		total++
		before[str(v["type"])]++
		cat := reclassify(v)
		if cat != "" {
			kept++
			after[cat]++
		}
		if show != "" && (show == "all" || (show == "kept") == (cat != "")) {
			if cat == "" {
				cat = "noise"
			}
			text, ok := v["command"].(string)
			if !ok {
				text = str(v["excerpt"])
			}
			fmt.Printf("%-24s %s %s\n", cat, clip(str(v["ts"]), 10), clip(strings.Join(strings.Fields(text), " "), 120))
		}
	}
	scope := "全期間"
	if days > 0 {
		scope = fmt.Sprintf("直近 %d 日", days)
	}
	fmt.Printf("対象: %s（%s、読み取りのみ）\n記録済み %d 件のうち、現在のルールで検出するものは %d 件（除外 %d 件）\n記録時の内訳: %s\n", path, scope, total, kept, total-kept, counts(before, ", ", 0))
	if len(after) > 0 {
		fmt.Println("再分類後の内訳:", counts(after, ", ", 0))
	}
	return 0, nil
}
func realPath(s string) string {
	path, err := filepath.EvalSymlinks(s)
	if err == nil {
		if p, err := filepath.Abs(path); err == nil {
			return p
		}
	}
	return s
}
