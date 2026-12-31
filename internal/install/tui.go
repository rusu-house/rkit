package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"rkit/internal/agent"
	cli "rkit/internal/args"
)

var TUI = cli.Topic{
	Name: "tui", Summary: "Choose detected agents and preview integrations in a terminal",
	Values: "--dir", Switches: dryFlag,
	Notes:   "Start in the current directory. Use left and right arrows to switch scopes. --dir pins the target directory. With --dry-run, nothing is written. Outside a terminal --dry-run lists available agents.",
	Example: "rkit tui\nrkit tui --dir ./project --dry-run",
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
	dir, err := filepath.EvalSymlinks(args.Default("--dir", "."))
	if err != nil {
		return err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return err
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return errors.New("--dir requires an existing directory")
	}
	rows, err := integrations()
	if err != nil {
		return err
	}
	m := menu{dir: dir, locked: args.Has("--dir"), dry: args.Has(dryFlag), rows: rows}
	if i := slices.IndexFunc(rows, func(r integration) bool { return r.detected }); i >= 0 {
		m.cursor = i
	}
	if !terminal(os.Stdin) || !terminal(os.Stdout) {
		if !m.dry {
			return errors.New("rkit tui は対話端末で開いてください。検出結果だけを見るには rkit tui --dry-run を使います")
		}
		fmt.Print(m.inventory())
		return nil
	}
	apply, err := interact(&m)
	if err != nil {
		return err
	}
	if !apply {
		fmt.Println("変更はありません。")
		return nil
	}
	if err := m.selection().apply(m.preview); err != nil {
		return errors.New(visible(err.Error()))
	}
	fmt.Printf("%s に %s の連携を反映しました（%d 件）。\n", m.scope(), m.titles(), len(m.preview))
	return nil
}

const pageSize = 7

type menu struct {
	dir                 string
	locked, dry, global bool
	rows                []integration
	cursor              int
	picked              []string
	browse              []string
	index               int
	reviewing           bool
	preview             []change
	message             string
}

func (m *menu) selection() selection {
	dir := m.dir
	if m.global {
		dir = ""
	}
	return selection{dir, m.picked}
}
func (m *menu) scope() string {
	if m.global {
		return "ユーザー全体"
	}
	if m.browse != nil {
		return visible(m.browse[0])
	}
	return visible(m.dir)
}
func (m *menu) titles() string {
	var titles []string
	for _, id := range m.picked {
		titles = append(titles, agent.Lookup(id).Title)
	}
	return strings.Join(titles, "  +  ")
}

// Paths and filesystem errors may contain terminal control sequences.
func visible(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return '�'
		}
		return r
	}, s)
}
func (m *menu) inventory() string {
	var b strings.Builder
	for i, r := range m.rows {
		mark, state := "[ ]", "検出"
		if !r.detected {
			mark, state = "[-]", "未検出"
		}
		if r.linked {
			state += "   ·   ユーザー連携済み"
		}
		if slices.Contains(m.picked, r.id) {
			mark = "[x]"
		}
		lead := "  "
		if i == m.cursor {
			lead = "› "
		}
		fmt.Fprintf(&b, "  %s%s  %-14s %s\n", lead, mark, r.title, state)
	}
	return b.String()
}

func (m *menu) render() string {
	var b strings.Builder
	header := func(title string) {
		fmt.Fprintf(&b, "\n  \033[1;36mrkit\033[0m   /   \033[1m%s\033[0m", title)
		if m.dry {
			b.WriteString("   [確認のみ]")
		}
		fmt.Fprintf(&b, "\n\n  %s\n\n", m.scope())
	}
	switch {
	case m.browse != nil:
		header("ディレクトリを選択")
		start := m.index / pageSize * pageSize
		for i := start; i < min(len(m.browse), start+pageSize); i++ {
			lead := "  "
			if i == m.index {
				lead = "› "
			}
			name := visible(filepath.Base(m.browse[i])) + "/"
			if i == 0 {
				name = "ここを使う"
			} else if i == 1 {
				name = "../"
			}
			fmt.Fprintf(&b, "  %s%s\n", lead, name)
		}
		fmt.Fprintf(&b, "\n  %d / %d   ↑↓ 選択   ← 親へ   → 開く   Enter 決定   b 戻る\n", m.index+1, len(m.browse))
	case m.reviewing:
		header("変更を確認   2/2")
		writes, removes, archives := len(m.preview), 0, 0
		for _, c := range m.preview {
			if c.remove {
				removes++
				writes--
			} else if c.archive != "" {
				archives++
				writes--
			}
		}
		fmt.Fprintf(&b, "  %s    ·    書込 %d   削除 %d   退避 %d\n", m.titles(), writes, removes, archives)
		if m.global {
			b.WriteString("  実行中のエージェントと PR 監視を止めてから反映してください。\n")
		} else {
			b.WriteString("  この場所の指示とスキルだけを更新します。\n")
		}
		b.WriteString("\n")
		for _, c := range m.preview[m.index:min(m.index+pageSize, len(m.preview))] {
			verb := "書込"
			if c.remove {
				verb = "削除"
			} else if c.archive != "" {
				verb = "退避"
			} else if c.claim {
				verb = "追加"
			}
			path := c.path
			if !m.global {
				path, _ = filepath.Rel(m.dir, path)
			}
			fmt.Fprintf(&b, "  %s  %s\n", verb, visible(path))
		}
		if len(m.preview) == 0 {
			b.WriteString("  変更はありません。\n")
		}
		b.WriteString("\n  ")
		if !m.dry && len(m.preview) > 0 {
			b.WriteString("\033[1;36my 反映\033[0m   ")
		}
		if len(m.preview) > pageSize {
			fmt.Fprintf(&b, "↑↓ %d–%d/%d   Space 次頁   ", m.index+1, m.index+pageSize, len(m.preview))
		}
		b.WriteString("← 戻る   q 終了\n")
	default:
		header("連携先を選択   1/2")
		if m.global {
			b.WriteString("  本体と選択先の連携を追加・更新します。未選択の連携は残ります。\n  設定がなければ最初に選んだエージェントで起動します。\n")
		} else {
			b.WriteString("  このディレクトリに指示とスキルを配置します。\n  ユーザー設定・フックは変更しません。\n")
		}
		b.WriteString("\n" + m.inventory() + "\n")
		if !m.global && len(m.picked) > 0 {
			seen := map[projectLayout]bool{}
			for _, id := range m.picked {
				target := installers[id].project
				if seen[target] {
					continue
				}
				seen[target] = true
				fmt.Fprintf(&b, "  %s   %s/  ", target.guide, target.skills)
				var readers []string
				for _, row := range m.rows {
					if installers[row.id].project == target {
						readers = append(readers, row.title)
					}
				}
				fmt.Fprintf(&b, "（%s）\n", strings.Join(readers, "・"))
			}
		}
		if !m.locked {
			if m.global {
				b.WriteString("  ← ディレクトリに戻る\n")
			} else {
				b.WriteString("  → ユーザー全体に切替   d 場所を選択\n")
			}
		}
		b.WriteString("  ↑↓ 移動   Space 複数選択   Enter 確認   q 終了\n")
	}
	if m.message != "" {
		fmt.Fprintf(&b, "\n  \033[33m%s\033[0m\n", visible(m.message))
	}
	return b.String()
}

func (m *menu) folders(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	list := []string{dir, filepath.Dir(dir)}
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			list = append(list, filepath.Join(dir, e.Name()))
		}
	}
	m.browse, m.index = list, 0
	return nil
}

func (m *menu) key(k byte) (done, apply bool) {
	m.message = ""
	if k == 'q' || k == 3 || k == 4 || k == 26 {
		return true, false
	}
	step := 0
	if k == 'j' {
		step = 1
	} else if k == 'k' {
		step = -1
	}
	enter := k == '\r' || k == '\n'
	switch {
	case m.browse != nil:
		m.index = min(max(m.index+step, 0), len(m.browse)-1)
		if k == 'b' {
			m.browse = nil
		} else if k == 'h' {
			if err := m.folders(m.browse[1]); err != nil {
				m.message = err.Error()
			}
		} else if enter || k == 'l' {
			if m.index == 0 && enter {
				m.dir = m.browse[0]
				m.browse = nil
			} else if err := m.folders(m.browse[m.index]); err != nil {
				m.message = err.Error()
			}
		}
	case m.reviewing:
		m.index = max(0, min(m.index+step, len(m.preview)-pageSize))
		if k == ' ' {
			m.index = max(0, min(m.index+pageSize, len(m.preview)-pageSize))
		}
		if k == 'b' || k == 'h' {
			m.reviewing = false
			m.preview = nil
		}
		if k == 'y' && !m.dry && len(m.preview) > 0 {
			return true, true
		}
	case step != 0:
		m.cursor = (m.cursor + step + len(m.rows)) % len(m.rows)
	case !m.locked && (k == '\t' || k == 'l' && !m.global || k == 'h' && m.global):
		m.global = !m.global
		m.picked = nil
	case k == 'd' && !m.locked && !m.global:
		if err := m.folders(m.dir); err != nil {
			m.message = err.Error()
		}
	case k == ' ':
		r := m.rows[m.cursor]
		if !r.detected {
			m.message = r.title + " が PATH に見つかりません"
			break
		}
		if i := slices.Index(m.picked, r.id); i >= 0 {
			m.picked = slices.Delete(m.picked, i, i+1)
		} else {
			m.picked = append(m.picked, r.id)
		}
	case enter:
		err := m.selection().plan(true, func(p *plan) error {
			m.preview, m.index, m.reviewing = p.changes(), 0, true
			return nil
		})
		if err != nil {
			m.message = err.Error()
		}
	}
	return false, false
}
