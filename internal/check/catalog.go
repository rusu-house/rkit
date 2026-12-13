package check

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
)

var roles = map[string]string{
	"pr-explain-nudge":      "（任意）作成した PR の説明を促す",
	"pre-bash-guard":        "破壊的な操作をブロックする",
	"memory-failure":        "失敗の種類に一致する承認済みの対策を参照する",
	"post-edit-format":      "編集したファイルを自動で整形する",
	"capture-failure":       "（任意）テストやビルドの失敗を改善のヒントとして記録する",
	"capture-correction":    "ユーザーからの訂正を改善のヒントとして記録する",
	"session-start-nudge":   "（任意）過去の作業を振り返るよう促す",
	"herdr-mark-pane":       "Herdr のペインに coordinator/worker ラベルを付ける",
	"herdr-label-workspace": "Herdr のワークスペース名を最初のセッションのタイトルにする（人が付けた名前は上書きしない）",
	"post-pr-created":       "PR の作成を記録し、CI の監視を開始する",
	"review-gate":           "PR がないブランチの push に必要なレビューの完了を確認する",
	"resume-runs":           "会話の再開時に現在のリポジトリの PR 監視を条件付きで復旧する",
	"run-lifecycle":         "ワーカーの状態の変化と定期的な稼働通知を自動で記録する",
	"advisor-hook":          "相談役への質問をサンドボックスの外で中継",
	"stop-run-guard":        "最終報告を保存し、未解決のまま終了した作業を blocked に設定する",
	"stop-verify":           "（任意）テストが通るまで作業を完了できないようにする",
}

var optional = map[string]string{
	"stop-verify":         "Stop",
	"pr-explain-nudge":    "PostToolUse:Bash",
	"capture-failure":     "PostToolUseFailure:Bash",
	"session-start-nudge": "SessionStart",
}

func fields(text string) map[string]string {
	result := map[string]string{}
	body, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return result
	}
	block, _, closed := strings.Cut(body+"\n", "\n---\n")
	if !closed {
		return result
	}
	for _, line := range lines(block) {
		if key, value, ok := strings.Cut(line, ":"); ok && !strings.HasPrefix(strip(line), "#") {
			if _, duplicate := result[strip(key)]; duplicate {
				return nil
			}
			result[strip(key)] = strings.Trim(strip(value), `"`)
		}
	}
	return result
}

func sortedKeys[T any](items map[string]T) []string {
	keys := make([]string, 0, len(items))
	for key := range items {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

type binding struct {
	event   string
	matcher any
}

func hookRows(root string) (map[string][]binding, error) {
	hooks, err := readHooks(filepath.Join(root, manifestPath))
	if err != nil {
		return nil, err
	}
	if hooks == nil {
		return nil, errors.New("claude/hooks/hooks.json: hooks must be an object")
	}
	rows := map[string][]binding{}
	for _, h := range hooks {
		parts := strings.Fields(h.command)
		if len(parts) == 0 {
			return nil, errors.New("claude/hooks/hooks.json: missing hook command")
		}
		name := parts[len(parts)-1]
		item := binding{h.event, h.matcher}
		if !slices.ContainsFunc(rows[name], func(other binding) bool { return reflect.DeepEqual(item, other) }) {
			rows[name] = append(rows[name], item)
		}
	}
	for name, event := range optional {
		if _, ok := rows[name]; !ok {
			rows[name] = []binding{{event + "(任意)", nil}}
		}
	}
	return rows, nil
}

func (r *runner) catalogRoles() (outcome, error) {
	rows, err := hookRows(r.root)
	if err != nil {
		return fail, err
	}
	var issues []string
	for _, name := range sortedKeys(rows) {
		if _, ok := roles[name]; !ok {
			issues = append(issues, name+" has no entry in roles")
		}
	}
	for _, name := range sortedKeys(roles) {
		if _, ok := rows[name]; !ok {
			issues = append(issues, "Hook "+name+" is missing from claude/hooks/hooks.json")
		}
	}
	if len(issues) > 0 {
		return fail, errors.New(strings.Join(issues, "\n"))
	}
	r.print(r.out, "Verified %d hook roles against claude/hooks/hooks.json.", len(rows))
	return pass, nil
}

func catalogText(path string) (string, error) {
	text, reason := readText(path)
	if reason != "" {
		return "", fmt.Errorf("%s: %s", path, reason)
	}
	return strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text), nil
}

func tableCell(s string) string { return strings.ReplaceAll(s, "|", "\\|") }

func generateCatalog(root string) (string, error) {
	var out strings.Builder
	out.WriteString("# カタログ\n\n`go run ./cmd/check catalog` で frontmatter から自動生成。直接編集しない。\n")
	sections := []struct{ name, column, pattern string }{
		{"Skills", "起動", "shared/skills/*/SKILL.md"},
		{"Agents", "model", "shared/agents/*.md"},
	}
	for _, section := range sections {
		fmt.Fprintf(&out, "\n## %s\n\n| name | %s | 説明 |\n|---|---|---|\n", section.name, section.column)
		paths, err := records(root, "ls-files", "--", section.pattern)
		if err != nil {
			return "", err
		}
		if len(paths) == 0 {
			return "", fmt.Errorf("No tracked files matching %s", section.pattern)
		}
		slices.Sort(paths)
		for _, path := range paths {
			text, err := catalogText(filepath.Join(root, path))
			if err != nil {
				return "", err
			}
			f := fields(text)
			expected := strings.TrimSuffix(filepath.Base(path), ".md")
			if section.name == "Skills" {
				expected = filepath.Base(filepath.Dir(path))
			}
			if f["name"] != expected || f["description"] == "" || section.name == "Agents" && f["model"] == "" {
				return "", fmt.Errorf("%s: set name to %s and add a description. Agents also require model.", path, expected)
			}
			middle := f["model"]
			if section.name == "Skills" {
				middle = "自動/手動"
				if strings.EqualFold(f["disable-model-invocation"], "true") {
					middle = "手動"
				}
			}
			fmt.Fprintf(&out, "| %s | %s | %s |\n", tableCell(f["name"]), tableCell(middle), tableCell(f["description"]))
		}
	}
	out.WriteString("\n## Hooks\n\n| script | イベント | 役割 |\n|---|---|---|\n")
	rows, err := hookRows(root)
	if err != nil {
		return "", err
	}
	for _, name := range sortedKeys(rows) {
		if roles[name] == "" {
			return "", fmt.Errorf("Add a role for %s in internal/check/catalog.go", name)
		}
		var events []string
		for _, item := range rows[name] {
			event := item.event
			if nonempty(item.matcher) {
				value, ok := item.matcher.(string)
				if !ok {
					return "", errors.New("claude/hooks/hooks.json: matcher must be a string")
				}
				event += ":" + value
			}
			events = append(events, event)
		}
		fmt.Fprintf(&out, "| %s | %s | %s |\n", name, tableCell(strings.Join(events, ", ")), roles[name])
	}
	return out.String(), nil
}

func (r *runner) catalog(check bool) (outcome, error) {
	output, err := generateCatalog(r.root)
	if err != nil {
		return fail, err
	}
	if check {
		return pass, nil
	}
	_, err = io.WriteString(r.out, output)
	return pass, err
}
