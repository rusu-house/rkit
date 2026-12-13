package review

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	must      = "必ず直す"
	should    = "直したほうがよい"
	optional  = "任意"
	pass      = "合格"
	undecided = "判定不能"
	closed    = "閉じた"
	open      = "まだ開いている"
)

var (
	conditions     = map[string]string{"目的が未達": must, "普段の操作": must, "境界": must, "特別な条件": should}
	verdictLine    = regexp.MustCompile(`^[\s\p{Z}>*#-]*(?:(?:DONE|PARTIAL|BLOCKED)[\s\p{Z}]*[—–:：-]+[\s\p{Z}]*)?\**判定[\s\p{Z}*_]*[:：][\s\p{Z}*_]*(合格|要修正|判定不能)\**(?:$|[\s\p{Z}—–（(。、-])`)
	targetLine     = regexp.MustCompile("対象[\\s\\p{Z}]*[:：]?[\\s\\p{Z}]*`?([0-9a-fA-F]{4,})")
	separator      = regexp.MustCompile(`[\s\p{Z}]+[/—–][\s\p{Z}]+|[\s\p{Z}]*·[\s\p{Z}]*|／|｜|\|`)
	label          = regexp.MustCompile(`^[A-Z]{1,3}(?:\d{1,4}|\d{0,4}-[A-Z]{0,2}\d{1,3})$`)
	location       = regexp.MustCompile(`[A-Za-z0-9_./-]+\.[A-Za-z0-9]+:\d+(?:-\d+)?`)
	quotedLocation = regexp.MustCompile("`([A-Za-z0-9_./-]*[A-Za-z][A-Za-z0-9_./-]*:\\d+(?:-\\d+)?)`")
)

func clip(text string, n int) string {
	for i := range text {
		if n == 0 {
			return text[:i]
		}
		n--
	}
	return text
}

type item struct {
	Condition string `json:"condition"`
	ID        string `json:"id"`
	Location  string `json:"location"`
	Severity  string `json:"severity"`
	Summary   string `json:"summary"`
}
type mark struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}
type report struct {
	Closures []mark   `json:"closures"`
	Findings []item   `json:"findings"`
	Notes    []object `json:"notes"`
	Target   string   `json:"target"`
	Verdict  string   `json:"verdict"`
}

func severity(word string) bool { return word == must || word == should || word == optional }

func trim(chars string) func(rune) bool {
	return func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(chars, r) }
}
func bare(text string) string { return strings.TrimFunc(text, trim("*`#-—–>。、:：")) }

var markup = strings.NewReplacer("**", "", "`", "")

func plain(line string) string { return bare(markup.Replace(line)) }

func closure(line string) mark {
	start := strings.TrimLeftFunc(line, trim("|-*+>`"))
	end := strings.IndexFunc(start, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-')
	})
	if end <= 0 {
		return mark{}
	}
	cells := strings.Split(start[end:], "|")
	if len(cells) > 1 {
		cells = cells[1:]
		if strings.TrimSpace(cells[len(cells)-1]) == "" {
			cells = cells[:len(cells)-1]
		}
	}
	if len(cells) == 0 {
		return mark{}
	}
	lead := trim("*`:：—–-")
	column := strings.TrimLeftFunc(cells[0], lead)
	if severity(bare(column)) {
		column = strings.TrimLeftFunc(cells[len(cells)-1], lead)
	}
	for _, status := range []string{closed, open, "確かめられない"} {
		if strings.HasPrefix(column, status) {
			return mark{start[:end], status}
		}
	}
	return mark{}
}

type heading struct {
	line int
	item
}

func title(line string) (string, string) {
	rest := strings.TrimPrefix(strings.TrimLeftFunc(line, unicode.IsSpace), "* ")
	rest = strings.TrimLeftFunc(rest, trim("0123456789-+>#.)"))
	if v, ok := strings.CutPrefix(rest, "**"); ok {
		if bold, tail, ok := strings.Cut(v, "**"); ok && (strings.Contains(bold, must) || strings.Contains(bold, should) || strings.Contains(bold, optional)) {
			return bold, tail
		}
	}
	return line, ""
}
func place(title string) string {
	quoted := quotedLocation.FindStringSubmatchIndex(title)
	plain := location.FindStringIndex(title)
	if quoted != nil && (plain == nil || quoted[2] <= plain[0]) {
		return title[quoted[2]:quoted[3]]
	}
	if plain != nil {
		return title[plain[0]:plain[1]]
	}
	return ""
}
func parseHeading(line string) item {
	var f item
	count := 0
	for i, part := range separator.Split(line, 6) {
		if i == 5 || count >= 10 {
			break
		}
		for _, word := range strings.FieldsFunc(part, trim("・、（）()")) {
			if count >= 10 {
				break
			}
			word = bare(word)
			if word == "" || word == "+" {
				continue
			}
			count++
			if f.ID == "" {
				if count > 3 {
					return item{}
				}
				if label.MatchString(word) {
					f.ID = word
				} else if !severity(word) {
					if _, err := strconv.ParseUint(strings.TrimRight(word, "."), 10, 32); err != nil {
						return item{}
					}
				}
			}
			if count <= 8 && severity(word) && f.Severity == "" {
				f.Severity = word
			}
			if count <= 10 && conditions[word] != "" && f.Condition == "" {
				f.Condition = word
			}
		}
	}
	if f.ID == "" || f.Severity == "" {
		return item{}
	}
	head, tail := title(line)
	f.Location = place(head)
	if s := plain(tail); utf8.RuneCountInString(s) >= 8 && !strings.HasPrefix(s, "（") && !strings.HasPrefix(s, "(") {
		f.Summary = s
	}
	return f
}

var fenceStart = regexp.MustCompile("^(?:>[ \t]*)*(?:(?:[-+*]|[0-9]+[.)])[ \t]+)?(```+|~~~+)")

// Ignore examples through a matching closing fence or the end of their quote.
func skipExamples(lines []string) {
	start := -1
	fence := ""
	quoteDepth := 0
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		end := strings.TrimLeft(trimmed, "> \t")
		depth := strings.Count(trimmed[:len(trimmed)-len(end)], ">")
		// Leaving a blockquote ends its fenced example. Never pair the
		// opening marker with one in a subsequent, unrelated quote.
		if start >= 0 && depth < quoteDepth {
			clear(lines[start:i])
			start = -1
		}
		if start < 0 {
			if m := fenceStart.FindStringSubmatch(trimmed); m != nil {
				start, fence = i, m[1]
				quoteDepth = depth
			}
			continue
		}
		// A quoted fence may be sample text inside an outer block.
		if depth != quoteDepth {
			continue
		}
		if strings.HasPrefix(end, fence) && strings.Trim(end, fence[:1]) == "" {
			clear(lines[start : i+1])
			start = -1
		}
	}
}

func parseReport(text, reviewer string, round int) report {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	r := report{Closures: []mark{}, Findings: []item{}, Notes: []object{}}
	var headings []heading
	detailed := map[string]int{}
	opening := 0
	skipExamples(lines)
	for i, line := range lines {
		if r.Verdict == "" && opening < 5 && strings.TrimSpace(line) != "" && !strings.HasPrefix(line, "# ") {
			opening++
			if m := verdictLine.FindStringSubmatch(line); m != nil {
				r.Verdict = m[1]
				if t := targetLine.FindStringSubmatch(line); t != nil {
					r.Target = t[1]
				}
			}
		}
		if c := closure(line); c.ID != "" {
			r.Closures = append(r.Closures, c)
			continue
		}
		if f := parseHeading(line); f.ID != "" {
			headings = append(headings, heading{i, f})
			if f.Location != "" || f.Condition != "" {
				detailed[f.ID] = i
			}
		}
	}
	seen := map[string]bool{}
	for i, h := range headings {
		if seen[h.ID] || h.Condition == "" && h.Location == "" && detailed[h.ID] > h.line {
			continue
		}
		seen[h.ID] = true
		end := min(len(lines), h.line+40)
		if i+1 < len(headings) {
			end = min(end, headings[i+1].line)
		}
		if h.Location == "" {
			h.Location = location.FindString(lines[h.line])
		}
		for _, line := range lines[h.line+1 : end] {
			if strings.HasPrefix(line, "#") {
				break
			}
			if h.Location == "" {
				h.Location = location.FindString(line)
			}
			if h.Summary == "" {
				h.Summary = plain(line)
			}
		}
		h.Summary = clip(h.Summary, 120)
		r.Findings = append(r.Findings, h.item)
	}
	r.validate(reviewer, round)
	return r
}

func note(code, who string, round int, id, text string) object {
	return object{"code": code, "reviewer": who, "round": round, "finding": id, "text": text}
}
func (r *report) validate(who string, round int) {
	add := func(code, id, text string) { r.Notes = append(r.Notes, note(code, who, round, id, text)) }
	if r.Verdict == "" {
		add("no-verdict", "", "Missing verdict line")
	}
	required, extras := 0, 0
	for _, f := range r.Findings {
		id := f.ID
		if who != "" {
			id = who + "-" + id
		}
		if f.Severity == optional {
			extras++
			continue
		}
		if f.Severity == must {
			required++
		}
		if expected := conditions[f.Condition]; expected == "" {
			add("no-condition", id, "Missing finding condition")
		} else if expected != f.Severity {
			add("severity-mismatch", id, fmt.Sprintf("Condition '%s' requires severity '%s', got '%s'", f.Condition, expected, f.Severity))
		}
		if f.Location == "" {
			add("no-location", id, "Missing path:line")
		}
	}
	if r.Verdict == pass && required > 0 {
		add("verdict-mismatch", "", fmt.Sprintf("Pass verdict conflicts with %d must-fix findings", required))
	}
	if r.Verdict == "要修正" && required == 0 && round == 1 {
		add("verdict-mismatch", "", "Changes requested without a readable must-fix finding")
	}
	if extras > 5 {
		add("too-many-optional", "", fmt.Sprintf("Found %d optional findings. Limit: 5.", extras))
	}
}
