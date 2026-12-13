package hooks

import (
	"ai-harness/internal/adapter"
	"ai-harness/internal/core"
	"ai-harness/internal/origin"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

func markPane(args []string) error {
	pane := os.Getenv("HERDR_PANE_ID")
	if os.Getenv("HERDR_ENV") != "1" || pane == "" {
		return nil
	}
	if !slices.Contains(args, "--deferred") {
		if _, role := os.LookupEnv("AI_HARNESS_ROLE"); !role {
			launch, ok := os.LookupEnv("AI_HARNESS_LAUNCH_TERMINAL")
			if !ok {
				return nil
			}
			if session, ok := os.LookupEnv(adapter.HookHost().SessionEnv); ok && os.Getenv("AI_HARNESS_HOOK_AGENT") == "" {
				if err := origin.RegisterLaunch(session, launch); err != nil {
					return err
				}
			}
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		cmd := exec.Command(exe, "herdr-mark-pane", "--deferred")
		if err := cmd.Start(); err != nil {
			return err
		}
		return cmd.Process.Release()
	}
	scale, _ := strconv.ParseFloat(strings.TrimSpace(os.Getenv("AI_HARNESS_POLL_SCALE")), 64)
	if !(scale > 0 && scale <= 1) {
		scale = 1
	}
	time.Sleep(time.Duration(float64(5*time.Second) * scale))
	data, err := origin.Herdr("agent", "list")
	if err != nil {
		return err
	}
	agents, _ := obj(data["result"])["agents"].([]any)
	name := ""
	for _, a := range agents {
		if obj(a)["pane_id"] == pane {
			name = str(obj(a)["name"])
			break
		}
	}
	task := os.Getenv("AI_HARNESS_TASK_ID")
	_, run := os.LookupEnv("AI_HARNESS_RUN_DIR")
	var label string
	switch {
	case task != "" && !run:
		label = "coord:" + task
	case name != "":
		label = "wk:" + name
	default:
		cwd := adapter.ProjectDir()
		if cwd == "" {
			cwd, err = os.Getwd()
			if err != nil {
				return err
			}
		}
		label = "coord:" + strings.TrimSuffix(filepath.Base(cwd), "/")
	}
	err = exec.Command("herdr", "pane", "report-metadata", pane, "--source", adapter.HookHost().ID+"-role", "--display-agent", label).Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return nil
	}
	return err
}
func coordinator(agents []any, id string) object {
	var chosen object
	var lowest uint64
	for _, item := range agents {
		a := obj(item)
		if a["workspace_id"] != id || a["agent"] != adapter.HookHost().Herdr || str(a["name"]) != "" {
			continue
		}
		pane := str(a["pane_id"])
		n, err := strconv.ParseUint(pane[strings.LastIndex(pane, "p")+1:], 10, 64)
		if err != nil {
			n = ^uint64(0)
		}
		if chosen == nil || n < lowest {
			chosen = a
			lowest = n
		}
	}
	return chosen
}

var titlePrefix = regexp.MustCompile(`^[\pS\pZ\pC]+`)

func cellWidth(c rune) int {
	if unicode.In(c, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) || c >= 0x3000 && c <= 0x303f || c >= 0xff01 && c <= 0xff60 || c >= 0x1f300 && c <= 0x1faff || c >= 0x2e80 && c <= 0x2fff || c >= 0x31f0 && c <= 0x33ff || c >= 0xffe0 && c <= 0xffe6 {
		return 2
	}
	return 1
}
func proposed(ws, agent, written object, agents []any) string {
	id, label := str(ws["workspace_id"]), str(ws["label"])
	auto := written[id] == label
	for _, a := range agents {
		if obj(a)["workspace_id"] != id {
			continue
		}
		for _, k := range []string{"cwd", "foreground_cwd"} {
			if p := str(obj(a)[k]); p != "" && filepath.Base(p) == label {
				auto = true
			}
		}
	}
	if !auto {
		return ""
	}
	title := str(agent["terminal_title_stripped"])
	if title == "" {
		title = str(agent["terminal_title"])
	}
	title = strings.Join(strings.Fields(titlePrefix.ReplaceAllString(strings.TrimSpace(title), "")), " ")
	if title == "" {
		return ""
	}
	for _, id := range adapter.Native() {
		if strings.EqualFold(title, id) || strings.EqualFold(title, adapter.Lookup(id).Title) {
			return ""
		}
	}
	width, cut := 0, 0
	for i, c := range title {
		width += cellWidth(c)
		if width > 47 && cut == 0 {
			cut = i
		}
		if width > 48 {
			title = strings.TrimSpace(title[:cut]) + "…"
			break
		}
	}
	if title == label {
		return ""
	}
	return title
}
func saveLabel(path, id, label string) error {
	root := filepath.Dir(path)
	if err := os.MkdirAll(root, 0777); err != nil {
		return err
	}
	lock, err := core.Lock(filepath.Join(root, ".state.lock"), true)
	if err != nil {
		return err
	}
	defer lock.Close()
	state, err := core.Object(path)
	if err != nil {
		state = object{}
	}
	state[id] = label
	return core.AtomicJSON(path, state)
}
func labelWorkspace(all, write bool) error {
	pane, own := os.Getenv("HERDR_PANE_ID"), os.Getenv("HERDR_WORKSPACE_ID")
	_, run := os.LookupEnv("AI_HARNESS_RUN_DIR")
	if !all && (os.Getenv("HERDR_ENV") != "1" || pane == "" || own == "" || run) {
		return nil
	}
	spaces, err := origin.Herdr("workspace", "list")
	if err != nil {
		return err
	}
	data, err := origin.Herdr("agent", "list")
	if err != nil {
		return err
	}
	agents, ok := obj(data["result"])["agents"].([]any)
	if !ok {
		return errors.New("invalid agents")
	}
	if os.Getenv("HOME") == "" {
		return errors.New(noHome)
	}
	root := os.Getenv("AI_HARNESS_STATE_DIR")
	if root == "" {
		base := os.Getenv("XDG_STATE_HOME")
		if !filepath.IsAbs(base) {
			base = filepath.Join(os.Getenv("HOME"), ".local/state")
		}
		root = filepath.Join(base, "ai-harness")
	}
	path := filepath.Join(root, "herdr-workspace-labels.json")
	written, _ := core.Object(path)
	workspaces, ok := obj(spaces["result"])["workspaces"].([]any)
	if !ok {
		return errors.New("invalid workspaces")
	}
	for _, item := range workspaces {
		ws := obj(item)
		id := str(ws["workspace_id"])
		agent := coordinator(agents, id)
		if agent == nil || !all && (id != own || agent["pane_id"] != pane) {
			continue
		}
		label := proposed(ws, agent, written, agents)
		if label == "" {
			continue
		}
		if all {
			fmt.Printf("%s: %s -> %s\n", id, str(ws["label"]), label)
		}
		if write {
			if _, err := origin.Herdr("workspace", "rename", id, label); err != nil {
				return err
			}
			if err := saveLabel(path, id, label); err != nil {
				return err
			}
		}
	}
	if all && !write {
		fmt.Println("dry run; re-run with --apply to rename")
	}
	return nil
}
