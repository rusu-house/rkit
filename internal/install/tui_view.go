package install

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"rkit/internal/agent"
)

func (m *menu) scope() string {
	if m.global {
		return "ユーザー全体"
	}
	if m.page == folderPage {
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

func cursorMark(selected bool) string {
	if selected {
		return "› "
	}
	return "  "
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
		fmt.Fprintf(&b, "  %s%s  %-14s %s\n", cursorMark(i == m.cursor), mark, r.title, state)
	}
	return b.String()
}

func (m *menu) render() string {
	var b strings.Builder
	switch m.page {
	case folderPage:
		m.writeFolders(&b)
	case previewPage:
		m.writePreview(&b)
	case agentPage:
		m.writeAgents(&b)
	}
	if m.message != "" {
		fmt.Fprintf(&b, "\n  \033[33m%s\033[0m\n", visible(m.message))
	}
	return b.String()
}

func (m *menu) writeHeader(b *strings.Builder, title string) {
	fmt.Fprintf(b, "\n  \033[1;36mrkit\033[0m   /   \033[1m%s\033[0m", title)
	if m.dry {
		b.WriteString("   [確認のみ]")
	}
	fmt.Fprintf(b, "\n\n  %s\n\n", m.scope())
}

func (m *menu) writeFolders(b *strings.Builder) {
	m.writeHeader(b, "ディレクトリを選択")
	start := m.index / pageSize * pageSize
	for i := start; i < min(len(m.browse), start+pageSize); i++ {
		var name string
		switch i {
		case 0:
			name = "ここを使う"
		case 1:
			name = "../"
		default:
			name = visible(filepath.Base(m.browse[i])) + "/"
		}
		fmt.Fprintf(b, "  %s%s\n", cursorMark(i == m.index), name)
	}
	fmt.Fprintf(b, "\n  %d / %d   ↑↓ 選択   ← 親へ   → 開く   Enter 決定   b 戻る\n", m.index+1, len(m.browse))
}

func (kind changeKind) label() string {
	switch kind {
	case removeFile:
		return "削除"
	case archiveSkill:
		return "退避"
	case claimSkill:
		return "追加"
	default:
		return "書込"
	}
}

func (m *menu) writePreview(b *strings.Builder) {
	m.writeHeader(b, "変更を確認   2/2")
	counts := map[changeKind]int{}
	for _, c := range m.preview {
		counts[c.kind]++
	}
	fmt.Fprintf(b, "  %s    ·    書込 %d   削除 %d   退避 %d\n", m.titles(), counts[writeFile]+counts[claimSkill], counts[removeFile], counts[archiveSkill])
	if m.global {
		b.WriteString("  実行中のエージェントと PR 監視を止めてから反映してください。\n")
	} else {
		b.WriteString("  この場所の指示とスキルだけを更新します。\n")
	}
	b.WriteString("\n")
	for _, c := range m.preview[m.index:min(m.index+pageSize, len(m.preview))] {
		path := c.path
		if !m.global {
			path, _ = filepath.Rel(m.dir, path)
		}
		fmt.Fprintf(b, "  %s  %s\n", c.kind.label(), visible(path))
	}
	if len(m.preview) == 0 {
		b.WriteString("  変更はありません。\n")
	}
	b.WriteString("\n  ")
	if m.canApply() {
		b.WriteString("\033[1;36my 反映\033[0m   ")
	}
	if len(m.preview) > pageSize {
		fmt.Fprintf(b, "↑↓ %d–%d/%d   Space 次頁   ", m.index+1, m.index+pageSize, len(m.preview))
	}
	b.WriteString("← 戻る   q 終了\n")
}

func (m *menu) writeAgents(b *strings.Builder) {
	if m.canLaunch() {
		m.writeHeader(b, "ホーム")
		fmt.Fprintf(b, "  %s▶  %s を起動\n\n  \033[1m連携先を選択\033[0m\n", cursorMark(m.cursor == launcherRow), m.launcher.title)
	} else {
		m.writeHeader(b, "連携先を選択   1/2")
	}
	if m.global {
		b.WriteString("  本体と選択先の連携を追加・更新します。未選択の連携は残ります。\n  設定がなければ最初に選んだエージェントで起動します。\n")
	} else {
		b.WriteString("  このディレクトリに指示とスキルを配置します。\n  ユーザー設定・フックは変更しません。\n")
	}
	b.WriteString("\n" + m.inventory() + "\n")
	if !m.global {
		m.writeTargets(b)
	}
	if !m.locked {
		if m.global {
			b.WriteString("  ← ディレクトリに戻る\n")
		} else {
			b.WriteString("  → ユーザー全体に切替   d 場所を選択\n")
		}
	}
	if m.cursor == launcherRow {
		b.WriteString("  ↑↓ 移動   Enter 起動   q 終了\n")
	} else {
		b.WriteString("  ↑↓ 移動   Space 複数選択   Enter 確認   q 終了\n")
	}
}

func (m *menu) writeTargets(b *strings.Builder) {
	for _, id := range projectAgents(m.picked) {
		target := installers[id].project
		var readers []string
		for _, row := range m.rows {
			if installers[row.id].project == target {
				readers = append(readers, row.title)
			}
		}
		fmt.Fprintf(b, "  %s   %s/  （%s）\n", target.guide, target.skills, strings.Join(readers, "・"))
	}
}
