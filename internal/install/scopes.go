package install

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"rkit/internal/agent"
	"rkit/internal/config"
)

type projectLayout struct {
	guide, skills string
	block         marks
}

// Some hosts discover the same files. Install a single copy even if both
// are chosen, without embedding this machine's paths in a repository.
var sharedLayout = projectLayout{"AGENTS.md", ".agents/skills", agentsBlock}

type integration struct {
	id, title        string
	detected, linked bool
}

// PATH is untrusted. Discovery must never execute a candidate.
func detected(program string) bool {
	path, err := exec.LookPath(program)
	return err == nil && filepath.IsAbs(path)
}

func integrations() ([]integration, error) {
	_, share, err := homeAndShare()
	if err != nil {
		return nil, err
	}
	profile, err := readProfile(share)
	if err != nil {
		return nil, err
	}
	var rows []integration
	for _, id := range agent.BuiltIn() {
		host := agent.Lookup(id)
		rows = append(rows, integration{id, host.Title, detected(host.Program), profile.agents[id]})
	}
	return rows, nil
}

func initialSettings(p *plan, id string) (string, error) {
	file := filepath.Join(filepath.Dir(config.Pointer()), "rkit.local.json")
	if err := check(file); err != nil {
		return "", err
	}
	if _, err := os.Lstat(file); !os.IsNotExist(err) {
		return "", fmt.Errorf("既存の設定を確認して setup --config で指定してください。%s", file)
	}
	p.json(file, config.SingleAgent(id), false)
	return file, p.err
}

// Compare both directions: a custom user directory can contain the project
// destination or sit below it, even before either directory exists.
func overlaps(a, b string) bool {
	if runtime.GOOS == "darwin" {
		a, b = strings.ToLower(a), strings.ToLower(b)
	}
	rel, err := filepath.Rel(a, b)
	if err == nil && filepath.IsLocal(rel) {
		return true
	}
	rel, err = filepath.Rel(b, a)
	return err == nil && filepath.IsLocal(rel)
}

func projectRoot(dir string, selected []string) error {
	if !filepath.IsAbs(dir) || dir == "/" {
		return errors.New("作業用のディレクトリを選んでください")
	}
	if err := check(dir); err != nil {
		return err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("ディレクトリではありません。%s", dir)
	}
	home, share, err := homeAndShare()
	if err != nil {
		return err
	}
	if h, err := os.Stat(home); err == nil && os.SameFile(info, h) {
		return errors.New("ホームの代わりに作業用のディレクトリを選んでください")
	}
	roots := []string{share, filepath.Dir(config.Pointer()), filepath.Join(home, ".agents/skills")}
	if configured := os.Getenv("RKIT_SKILLS_DIR"); configured != "" {
		roots = append(roots, configured)
	}
	for _, id := range agent.BuiltIn() {
		roots = append(roots, installers[id].userDir(home))
	}
	for _, root := range roots {
		global, err := resolve(root)
		if err != nil {
			return err
		}
		for _, id := range selected {
			layout := installers[id].project
			for _, dest := range []string{layout.guide, layout.skills} {
				if overlaps(global, filepath.Join(dir, dest)) {
					return fmt.Errorf("%s はユーザー全体の設定場所と重なります。別のディレクトリを選んでください", dest)
				}
			}
		}
	}
	return nil
}

// Keep the first selected agent for each shared destination. Both the
// preview and the installation must use the same order.
func projectAgents(selected []string) []string {
	var ids []string
	seen := map[projectLayout]bool{}
	for _, id := range selected {
		layout := installers[id].project
		if !seen[layout] {
			ids = append(ids, id)
			seen[layout] = true
		}
	}
	return ids
}

func projectPlan(dir string, selected []string) (*plan, error) {
	selected = projectAgents(selected)
	if err := projectRoot(dir, selected); err != nil {
		return nil, err
	}
	p := &plan{}
	body, _ := (options{mode: "interactive"}).bundleInstructions()
	for _, id := range selected {
		adapter, err := installers.Require(id)
		if err != nil {
			return nil, err
		}
		layout := adapter.project
		skills := filepath.Join(dir, layout.skills)
		if err := check(skills); err != nil {
			return nil, err
		}
		p.block(filepath.Join(dir, layout.guide), layout.block, body, false)
		if p.err != nil {
			return nil, p.err
		}
		if _, err := (installation{}).managedSkills(p, skills, "~/.local/state/rkit/learnings"); err != nil {
			return nil, err
		}
	}
	return p, p.err
}

type selection struct {
	dir string // Empty means the current user's installation.
	ids []string
}

func (s selection) plan(dry bool, visit func(*plan) error) error {
	if len(s.ids) == 0 {
		return errors.New("連携するエージェントを選んでください")
	}
	for _, id := range s.ids {
		host := agent.Lookup(id)
		if !detected(host.Program) {
			return fmt.Errorf("%s が PATH に見つかりません", host.Title)
		}
	}
	if s.dir == "" {
		o := options{agent: strings.Join(s.ids, ","), dry: dry}
		return o.installWith(s.ids[0], visit)
	}
	p, err := projectPlan(s.dir, s.ids)
	if err != nil {
		return err
	}
	return visit(p)
}

// Rebuild after confirmation so edits made during preview aren't overwritten.
func (s selection) apply(preview []change) error {
	return s.plan(false, func(p *plan) error {
		if !slices.EqualFunc(preview, p.changes(), change.matches) {
			return errors.New("確認中に変更内容が変わりました。もう一度確認してください")
		}
		return p.execute(false, false)
	})
}
