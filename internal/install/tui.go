package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	cli "rkit/internal/args"
	"rkit/internal/config"
)

var TUI = cli.Topic{
	Name: "tui", Summary: "Choose detected agents and preview integrations in a terminal",
	Values: "--dir", Switches: dryFlag,
	Notes:   "Start in the current directory. Use left and right arrows to switch scopes. --dir pins the target directory. With --dry-run, nothing is written. Outside a terminal --dry-run lists available agents.",
	Example: "rkit tui\nrkit tui --dir ./project --dry-run",
}

// Interactive requires both ends to be terminals so redirected calls
// retain their original launch behavior.
func Interactive() bool { return terminal(os.Stdin) && terminal(os.Stdout) }

// Welcome returns the confirmed agent ID, or an empty ID after cancel or setup.
func Welcome() (string, error) {
	m, err := newMenu(".")
	if err != nil {
		return "", err
	}
	m.offerLauncher()
	return m.open()
}

func (m *menu) offerLauncher() {
	m.launcher = integration{}
	m.cursor = max(0, m.cursor)
	cfg, err := config.Load()
	if err != nil {
		m.message = err.Error()
		return
	}
	id := config.Orchestrator(cfg)["agent"]
	for _, r := range m.rows {
		if r.id == id && r.detected {
			m.launcher, m.startDir, m.cursor = r, m.dir, launcherRow
			return
		}
	}
}

func (m *menu) canLaunch() bool {
	return m.launcher.id != "" && m.dir == m.startDir && !m.global && len(m.picked) == 0
}

func runTUI(argv []string) error {
	args, err := TUI.Parse(argv)
	if err != nil {
		return err
	}
	if err = TUI.CheckOnce(args); err != nil {
		return err
	}
	if len(args.Pos) != 0 {
		return errors.New("Use rkit tui --dir PATH")
	}
	m, err := newMenu(args.Default("--dir", "."))
	if err != nil {
		return err
	}
	m.locked, m.dry = args.Has("--dir"), args.Has(dryFlag)
	if !Interactive() {
		if !m.dry {
			return errors.New("rkit tui は対話端末で開いてください。検出結果だけを見るには rkit tui --dry-run を使います")
		}
		fmt.Print(m.inventory())
		return nil
	}
	_, err = m.open()
	return err
}

func newMenu(path string) (*menu, error) {
	dir, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return nil, errors.New("--dir requires an existing directory")
	}
	rows, err := integrations()
	if err != nil {
		return nil, err
	}
	m := &menu{dir: dir, rows: rows}
	if i := slices.IndexFunc(rows, func(r integration) bool { return r.detected }); i >= 0 {
		m.cursor = i
	}
	return m, nil
}

func (m *menu) open() (string, error) {
	action, err := interact(m)
	if err != nil {
		return "", err
	}
	switch action {
	case menuLaunch:
		return m.launcher.id, nil
	case menuApply:
		if err := m.selection().apply(m.preview); err != nil {
			return "", errors.New(visible(err.Error()))
		}
		fmt.Printf("%s に %s の連携を反映しました（%d 件）。\n", m.scope(), m.titles(), len(m.preview))
	default:
		fmt.Println("変更はありません。")
	}
	return "", nil
}

type menuPage uint8

const (
	agentPage menuPage = iota
	folderPage
	previewPage
)

// Leave the terminal before launching an agent or writing any files.
type menuAction uint8

const (
	menuContinue menuAction = iota
	menuCancel
	menuApply
	menuLaunch
)

const (
	pageSize    = 7
	launcherRow = -1 // The launcher precedes the first agent, when available.
)

type menu struct {
	dir                 string
	locked, dry, global bool
	page                menuPage
	message             string

	launcher integration
	startDir string
	rows     []integration
	cursor   int
	picked   []string

	index   int // Selected folder or first visible change.
	browse  []string
	preview []change
}

func (m *menu) selection() selection {
	dir := m.dir
	if m.global {
		dir = ""
	}
	return selection{dir, m.picked}
}

func (m *menu) browseFolder(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		m.message = err.Error()
		return
	}
	list := []string{dir, filepath.Dir(dir)}
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			list = append(list, filepath.Join(dir, e.Name()))
		}
	}
	m.page, m.browse, m.index = folderPage, list, 0
}

func (m *menu) key(k byte) menuAction {
	m.message = ""
	switch k {
	case 'q', 3, 4, 26:
		return menuCancel
	case '\n':
		k = '\r'
	}
	switch m.page {
	case folderPage:
		m.folderKey(k)
	case previewPage:
		return m.previewKey(k)
	case agentPage:
		return m.agentKey(k)
	}
	return menuContinue
}

func (m *menu) folderKey(k byte) {
	switch k {
	case 'j':
		m.index = min(m.index+1, len(m.browse)-1)
	case 'k':
		m.index = max(0, m.index-1)
	case 'b':
		m.page, m.browse = agentPage, nil
	case 'h':
		m.browseFolder(m.browse[1])
	case '\r', 'l':
		if m.index == 0 && k == '\r' {
			m.cursor = max(m.cursor, 0)
			m.dir = m.browse[0]
			m.page, m.browse = agentPage, nil
			return
		}
		m.browseFolder(m.browse[m.index])
	}
}

func (m *menu) canApply() bool {
	return !m.dry && len(m.preview) > 0
}

func (m *menu) previewKey(k byte) menuAction {
	last := max(0, len(m.preview)-pageSize)
	switch k {
	case 'j':
		m.index = min(m.index+1, last)
	case 'k':
		m.index = max(0, m.index-1)
	case ' ':
		m.index = min(m.index+pageSize, last)
	case 'b', 'h':
		m.page, m.preview = agentPage, nil
	case 'y':
		if m.canApply() {
			return menuApply
		}
	}
	return menuContinue
}

func (m *menu) agentKey(k byte) menuAction {
	switch k {
	case 'j':
		m.moveCursor(1)
	case 'k':
		m.moveCursor(-1)
	case '\t':
		m.setGlobal(!m.global)
	case 'l':
		m.setGlobal(true)
	case 'h':
		m.setGlobal(false)
	case 'd':
		if !m.locked && !m.global {
			m.browseFolder(m.dir)
		}
	case ' ':
		if m.cursor != launcherRow {
			m.toggle(m.rows[m.cursor])
		}
	case '\r':
		if m.cursor == launcherRow {
			return m.confirmLaunch()
		}
		err := m.selection().plan(true, func(p *plan) error {
			m.page, m.preview, m.index = previewPage, p.changes(), 0
			return nil
		})
		if err != nil {
			m.message = err.Error()
		}
	}
	return menuContinue
}

func (m *menu) confirmLaunch() menuAction {
	if !m.canLaunch() {
		return menuContinue
	}
	id := m.launcher.id
	m.offerLauncher()
	if id != m.launcher.id {
		m.message = "起動設定が変わりました。連携先を確認してください"
		return menuContinue
	}
	return menuLaunch
}

func (m *menu) setGlobal(global bool) {
	if m.locked || global == m.global {
		return
	}
	m.cursor = max(m.cursor, 0)
	m.global = global
	m.picked = nil
}

func (m *menu) moveCursor(step int) {
	first := 0
	if m.canLaunch() {
		first = launcherRow
	}
	m.cursor += step
	if m.cursor < first {
		m.cursor = len(m.rows) - 1
	} else if m.cursor == len(m.rows) {
		m.cursor = first
	}
}

func (m *menu) toggle(row integration) {
	if !row.detected {
		m.message = row.title + " が PATH に見つかりません"
		return
	}
	if i := slices.Index(m.picked, row.id); i >= 0 {
		m.picked = slices.Delete(m.picked, i, i+1)
	} else {
		m.picked = append(m.picked, row.id)
	}
}
