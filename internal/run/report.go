package run

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"rkit/internal/core"
	"strconv"
	"strings"
	"unicode"
)

type result struct {
	value, headline string
	missing         []string
	fields          object
}

func readResult(report string) result {
	label := func(line string) string {
		return strings.TrimLeftFunc(line, func(c rune) bool { return unicode.IsSpace(c) || strings.ContainsRune("#*_>`-", c) })
	}
	raw, hidden := strings.Split(report, "\n"), strings.Split(core.Sanitize(report, -1), "\n")
	var lines, shown []string
	for i := range min(len(raw), len(hidden)) {
		if text := label(hidden[i]); text != "" {
			lines = append(lines, label(raw[i]))
			shown = append(shown, text)
		}
	}
	out := result{value: "unstated"}
	if len(lines) == 0 {
		return out
	}
	out.fields = object{"verified": strings.Contains(report, "確かめたこと")}
	for i, line := range lines {
		if strings.Contains(line, "未検証") {
			out.fields["unverified"] = core.Sanitize(strings.Join(shown[i:min(i+2, len(shown))], " "), 160)
			break
		}
	}
	for _, name := range []string{"DONE", "PARTIAL", "BLOCKED"} {
		tail, ok := strings.CutPrefix(lines[0], name)
		if !ok || tail != "" && strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789", rune(tail[0])) {
			continue
		}
		out.value = strings.ToLower(name)
		head := strings.TrimFunc(strings.TrimPrefix(shown[0], name), func(c rune) bool { return unicode.IsSpace(c) || strings.ContainsRune(":：*_`.-", c) })
		if head == "" && len(shown) > 1 {
			head = shown[1]
		}
		out.headline = core.Sanitize(head, 160)
		if name == "DONE" {
			return out
		}
		cleanLabel := strings.NewReplacer("*", "", "`", "", "：", ":")
		for _, section := range []string{"Tried:", "Options:"} {
			found := false
			for _, line := range lines[1:] {
				if strings.HasPrefix(strings.ToLower(cleanLabel.Replace(line)), strings.ToLower(section)) {
					found = true
					break
				}
			}
			if !found {
				out.missing = append(out.missing, section)
			}
		}
		break
	}
	return out
}
func (r result) complete() bool { return r.value != "unstated" && len(r.missing) == 0 }
func (r result) prompt() string {
	if r.value == "unstated" {
		return "最終報告に、作業がどう終わったかが書かれていない。報告を送り直す。" + reportFormat
	}
	return fmt.Sprintf("%s で止まる前に: 別のやり方を試していないか、相談役に聞いていないなら、それをしてから続ける。試したうえで止まるなら、%s で始まる行を加えて報告を送り直す。%s", strings.ToUpper(r.value), strings.Join(r.missing, " で始まる行と "), reportFormat)
}

const continueLimit = 3

func continued(s object, key string) int {
	c := core.Obj(s["stop_continued"])
	if c["key"] != key {
		return 0
	}
	return int(core.Int(c["count"], 0))
}

func continuation(n int, criteria []string) string {
	var b strings.Builder
	b.WriteString("ツールを呼ばないメッセージで手番が終わった。このメッセージは途中の報告として扱い、完了とはみなさない。")
	if len(criteria) > 0 {
		b.WriteString("run.json の受け入れ基準:")
		for i, c := range criteria[:min(len(criteria), 5)] {
			fmt.Fprintf(&b, " %d) %s", i+1, core.Sanitize(c, 200))
		}
		if len(criteria) > 5 {
			fmt.Fprintf(&b, " ほか %d 件", len(criteria)-5)
		}
		b.WriteString("。")
	}
	b.WriteString("満たしていない基準が残っていて、何にも止められていなければ、そのまま続ける。権限による拒否や人の判断待ちのように、自分では解けない理由で止まっているなら、作業を続けずに、その理由を書いた最終報告を BLOCKED か PARTIAL で始めて送り直す。すべて満たしたら最終報告を送る。")
	if n >= continueLimit {
		b.WriteString("自動で続きを促すのはこれが最後なので、次にツールを呼ばずに手番を終えるときは最終報告の形で送る。")
	}
	return b.String() + reportFormat
}
func (r result) handoff() (string, string) {
	switch r.value {
	case "done":
		return "worker reported DONE; the coordinator has not accepted it yet", "coordinator checks report.md against the acceptance criteria, then marks the run completed or sends a follow-up"
	case "unstated":
		return "worker stopped without a route-specific terminal outcome", "coordinator reviews report.md and chooses resume, reroute, or escalation"
	default:
		return "worker reported " + strings.ToUpper(r.value) + ": " + r.headline, "coordinator reads Tried and Options in report.md, then picks an option, reroutes, or escalates"
	}
}

func replaceReport(dir, contents string) error {
	path := filepath.Join(dir, "report.md")
	if old, err := os.ReadFile(path); err == nil && string(old) != contents {
		previous := filepath.Join(dir, "reports", core.Digest(string(old))[:16]+".md")
		if !core.IsFile(previous) {
			if err := core.AtomicText(previous, old); err != nil {
				return err
			}
		}
	}
	return core.AtomicText(path, []byte(contents))
}

var requestToken = regexp.MustCompile("^[a-f0-9]{32}$")

func evidencePath(dir string, s object, report string) string {
	path := filepath.Join(dir, "report.md")
	if report == "" {
		return path
	}
	request := core.Obj(s["followup_request"])
	token := core.Str(request["token"])
	if request["delivery"] == "inbox" && request["outcome"] == "received" && requestToken.MatchString(token) {
		brief := core.Str(request["brief"])
		contents := fmt.Sprintf("# Follow-up exchange\n\n## Request\n\n%s\n\n## Response\n\n%s\n", core.Sanitize(brief, -1), core.Sanitize(report, -1))
		if saved := exchange(dir, token, contents); saved != "" {
			path = saved
		}
	}
	relative, _ := filepath.Rel(dir, path)
	s["report_evidence"] = relative
	return path
}
func exchange(dir, token, contents string) string {
	folder := filepath.Join(dir, "followups", token)
	path := filepath.Join(folder, "exchange.md")
	hash := core.Digest(contents)
	if prior, err := os.ReadFile(path); err == nil && string(prior) != contents {
		path = filepath.Join(folder, "exchange-"+hash+".md")
	}
	if core.IsFile(path) {
		return path
	}
	if err := core.AtomicText(path, []byte(contents)); err == nil {
		return path
	} else {
		fmt.Fprintln(os.Stderr, "Could not save the exchange under followups:", clean(err.Error()))
	}
	fallback := filepath.Join(dir, "exchange-"+token+"-"+hash+".md")
	if !core.IsFile(fallback) {
		if err := core.AtomicText(fallback, []byte(contents)); err != nil {
			fmt.Fprintln(os.Stderr, "Could not save a fallback exchange:", clean(err.Error()))
			return ""
		}
	}
	return fallback
}
func reportNotice(dir string, s object, path string) bool {
	suffix := strconv.FormatInt(rev(s), 10)
	if filepath.Base(path) != "report.md" {
		relative, _ := filepath.Rel(dir, path)
		suffix = core.Digest(relative)
	}
	_, added, err := Store(s, "worker", "report", "hook:report:"+suffix, "Read "+path+".", "")
	if err == nil && added {
		err = save(dir, s)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Could not add a report notice to the inbox:", clean(err.Error()))
	}
	return added && err == nil
}
