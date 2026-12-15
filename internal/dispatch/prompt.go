package dispatch

import (
	"fmt"
	"os"
	"path/filepath"
	"rkit/internal/config"
	"rkit/internal/core"
	"strings"
)

const defaultBrief = "割り当て {assignment_id}。ほかの Herdr のワーカーは起動しない。最初に {run_json} と {status_json} を読む。確かめられたことを根拠と一緒に報告し、確かめられなかったことも報告する。"
const inputContract = "この割り当てが挙げるファイルやパスが読めないか存在しないときは、対象だと推測した別の文書で代用しない。作業を止め、そのパスと正確なエラーを書き、進行役が入力を直せるように、BLOCKED で始まる最終報告で終える。"

func quotedExe() (string, error) {
	if home := os.Getenv("HOME"); filepath.IsAbs(home) {
		if p := core.InstalledBin(home); core.IsRkit(p) {
			real, err := filepath.EvalSymlinks(p)
			return quote(real), err
		}
	}
	p, err := os.Executable()
	return quote(p), err
}

func history(dir string) string {
	s, _ := status(dir)
	var attempts []object
	for _, v := range array(s["attempts"]) {
		if a := obj(v); a != nil {
			attempts = append(attempts, a)
		}
	}
	if len(attempts) == 0 {
		return ""
	}
	var out strings.Builder
	fmt.Fprintf(&out, "\n\nこの run の以前の試行（%d 回）。そのやり方は繰り返さない。\n", len(attempts))
	if n := len(attempts) - 3; n > 0 {
		fmt.Fprintf(&out, "- 以前の試行のうち %d 回分は省いた。%s を参照する。\n", n, filepath.Join(dir, "attempts"))
		attempts = attempts[n:]
	}
	for _, a := range attempts {
		w := obj(a["worker"])
		var labels []string
		for _, key := range []string{"kind", "model", "role"} {
			if value := str(w[key]); value != "" {
				labels = append(labels, value)
			}
		}
		who := fallback(strings.Join(labels, "/"), fallback(a["actor"], "不明"))
		summary := fallback(strings.TrimRight(str(a["summary"]), ".。"), "要約の記録なし")
		fmt.Fprintf(&out, "- %s 回目の試行（%s）は %s で終わった: %s。", compact(a["attempt"]), who, str(a["state"]), summary)
		if next := str(a["next_action"]); next != "" {
			fmt.Fprintf(&out, " 記録された次の対応: %s。", strings.TrimRight(next, ".。"))
		}
		if report := str(a["report"]); report != "" {
			fmt.Fprintf(&out, " 報告: %s", report)
			if data, err := os.ReadFile(report); err == nil {
				var fields []string
				for _, line := range strings.Split(string(data), "\n") {
					if !strings.HasPrefix(line, "# Worker report") {
						fields = append(fields, strings.Fields(line)...)
					}
				}
				if len(fields) > 0 {
					fmt.Fprintf(&out, "\n  報告の抜粋: %s", core.Sanitize(strings.Join(fields, " "), 400))
				}
			}
		}
		out.WriteByte('\n')
	}
	out.WriteString("動く前に、それらの報告を読む。そこで確かめられたことから始め、根拠が得られなかったやり方は繰り返さず、別のやり方を選ぶ。\n\n")
	return out.String()
}

func roleOf(w, meta object) string {
	if str(w["role"]) == "" && meta["kind"] == "github-ci" {
		return "ci-manager"
	}
	return str(w["role"])
}
func instructions(file string) (string, error) {
	data, err := os.ReadFile(filepath.Join(assetRoot(), "shared/agents", file))
	if err != nil {
		return "", err
	}
	parts := strings.SplitN(string(data), "---", 3)
	return strings.TrimSpace(parts[len(parts)-1]), nil
}
func assignmentPrompt(dir string, w, current object, role string) (string, error) {
	exe, err := quotedExe()
	if err != nil {
		return "", err
	}
	template := fallback(w["brief"], str(current["brief"]))
	if template == "" {
		registry, _ := core.Object(filepath.Join(assetRoot(), config.Registry))
		template = fallback(obj(obj(registry["roles"])[role])["brief"], defaultBrief)
	}
	assignment := str(w["assignment_id"])
	body := template
	ci := strings.NewReplacer("{hooks_dir}/pr_watch.py", exe+" pr-watch", "<hooks_dir>/pr_watch.py", exe+" pr-watch", "{harness_bin}", exe, "<absolute harness path>", exe)
	if role == "ci-manager" {
		body = ci.Replace(body)
	}
	for _, pair := range [][2]string{{"{assignment_id}", assignment}, {"{run_json}", filepath.Join(dir, "run.json")}, {"{status_json}", filepath.Join(dir, "status.json")}, {"{run_dir}", dir}, {"{hooks_dir}", filepath.Join(assetRoot(), "claude/hooks")}} {
		body = strings.ReplaceAll(body, pair[0], pair[1])
	}
	if assignment != "" && !strings.Contains(template, "{assignment_id}") && !strings.Contains(template, assignment) {
		body = "割り当て " + assignment + "。" + body
	}
	guide := ""
	if role == "ci-manager" {
		meta, err := spec(dir)
		if err != nil {
			return "", err
		}
		native := obj(meta["trigger"])["native_watch"] == true
		if build := hosts[str(w["kind"])].ciPrompt; build != nil {
			note, err := build(exe, native, ci)
			if err != nil {
				return "", err
			}
			body += note
		}
	} else {
		guide = " この割り当てと一緒に、フックが rkit のワーカー向けの手引き（進行役への連絡、相談役への質問、書き込んでよい場所、報告の形式）を表示する。届いていなければ `" + exe + " worker guide " + quote(dir) + "` を実行する。"
	}
	if w["private_review_copy"] == true {
		body += "\nこのレビュー専用のチェックアウトでは、手元でテストを実行し、一時的なテストの出力を作ってよい。レビュー対象のソースは変更しない。"
	}
	if hosts[str(w["kind"])].reviewerPrompt && role == "reviewer" && str(w["settings"]) == "" {
		note, err := instructions("code-reviewer.md")
		if err != nil {
			return "", err
		}
		body += "\n\n" + note
	}
	return "[HERDR-WORKER] " + body + " " + history(dir) + inputContract + guide + " 正とするのはファイルで、Herdr のプロンプトは起こすための通知にすぎない。", nil
}
