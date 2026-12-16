package review

import (
	"errors"
	"fmt"
	"regexp"
	"rkit/internal/args"
	"rkit/internal/core"
	"slices"
	"strings"
)

var commitID = regexp.MustCompile(`^[0-9a-fA-F]{4,64}$`)

func resolveFix(cwd, raw string) string {
	if !commitID.MatchString(raw) {
		return ""
	}
	sha := value(cwd, "rev-parse", "--verify", "--quiet", "--end-of-options", raw+"^{commit}")
	if fullSHA.MatchString(sha) && strings.HasPrefix(sha, strings.ToLower(raw)) {
		return sha
	}
	return ""
}

var mention = regexp.MustCompile(`@[A-Za-z0-9][A-Za-z0-9._/-]*`)
var escapeCell = strings.NewReplacer("`", " ", "\n", " ", "|", "\\|")

func cell(text string) string { return mention.ReplaceAllString(escapeCell.Replace(text), "`$0`") }

func (f *finding) disposition() string {
	entry := core.Obj(f.Disposition)
	value := core.Str(entry["value"])
	text := "未定"
	switch entry["kind"] {
	case "fixed":
		text = "直した（" + value + "）"
	case "deferred":
		text = "見送り: " + value
	case "issue":
		text = "別 Issue: " + value
	}
	if c := f.Closure; c != nil {
		text += fmt.Sprintf("。レビューエージェントの再確認（%d 回目）: %s", c.Round, c.Status)
	}
	return text
}
func (l *ledger) table(who string) string {
	lines := []string{"| ID | 重大度 | 起きる条件 | 場所 | 内容 | 処置 |", "|---|---|---|---|---|---|"}
	for _, f := range l.Findings {
		id := f.ID
		if who != "" {
			if f.Reviewer != who {
				continue
			}
			id = strings.TrimPrefix(id, who+"-")
		}
		loc := f.Location
		if loc != "" {
			loc = "`" + loc + "`"
		}
		lines = append(lines, fmt.Sprintf("| %s | %s | %s | %s | %s | %s |", id, f.Severity, f.Condition, loc, cell(f.Summary), cell(f.disposition())))
	}
	if who != "" && len(lines) == 2 {
		return "前回までの指摘はありません。対象の差分を読み、今回の修正で新たな問題が生じていないか確認してください。"
	}
	return strings.Join(lines, "\n")
}

func (l *ledger) dispose(ids []string, kind, value string) error {
	var known, unknown []string
	for _, f := range l.Findings {
		known = append(known, f.ID)
	}
	for _, id := range ids {
		if !slices.Contains(known, id) {
			unknown = append(unknown, id)
		}
	}
	if len(unknown) > 0 {
		if len(known) == 0 {
			known = []string{"none"}
		}
		return fmt.Errorf("Unknown finding IDs: %s. Available: %s", strings.Join(unknown, ", "), strings.Join(known, ", "))
	}
	for _, f := range l.Findings {
		if !slices.Contains(ids, f.ID) {
			continue
		}
		entry := object{"kind": kind, "value": core.Sanitize(value, 500), "at": core.Timestamp()}
		// Recording a fix on a sibling branch must not discard earlier fixes.
		if prev := core.Obj(f.Disposition); kind == "fixed" && prev["kind"] == "fixed" {
			previous := core.Array(prev["previous_fixes"])
			if old := core.Str(prev["value"]); old != value && commitID.MatchString(old) && !slices.Contains(previous, any(old)) {
				previous = append(previous, old)
			}
			if len(previous) > 0 {
				entry["previous_fixes"] = previous
			}
		}
		f.Disposition = entry
	}
	return nil
}
func (r reviewRun) dispose(a args.Args) error {
	for _, kind := range []string{"fixed", "deferred", "issue"} {
		if !a.Has("--" + kind) {
			continue
		}
		value := strings.TrimSpace(a.Get("--" + kind))
		if value == "" {
			return errors.New("Missing commit, reason, or issue URL")
		}
		if kind == "fixed" && r.trigger["native"] == true {
			value = resolveFix(core.Str(r.spec["cwd"]), value)
			if value == "" {
				return errors.New("Specify a unique commit SHA for --fixed")
			}
		}
		l, err := r.update(func(l *ledger) error {
			if kind == "fixed" && r.trigger["native"] == true {
				for _, f := range l.Findings {
					prev := core.Obj(f.Disposition)
					if prev["kind"] == "fixed" && !fullSHA.MatchString(core.Str(prev["value"])) {
						if sha := resolveFix(core.Str(r.spec["cwd"]), core.Str(prev["value"])); sha != "" {
							prev["value"] = sha
						}
					}
				}
			}
			return l.dispose(a.Pos[1:], kind, value)
		})
		if err != nil {
			return err
		}
		// A receipt describes this write, not confirmations from another branch.
		if kind == "fixed" && r.trigger["native"] == true {
			l.Findings = slices.DeleteFunc(l.Findings, func(f *finding) bool { return !slices.Contains(a.Pos[1:], f.ID) })
			for _, f := range l.Findings {
				f.Closure = nil
			}
		} else {
			l = r.project(l, "")
		}
		fmt.Println(l.table(""))
		return nil
	}
	return errors.New("Specify one of --fixed COMMIT, --deferred REASON, or --issue URL")
}
