package pr

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"rkit/internal/core"
	"rkit/internal/run"
	"rkit/internal/shell"
)

type active struct {
	dir, cwd, goal, result string
	status                 object
	checks, optional       int
	stale                  bool
	idle                   time.Duration
}

func (a active) marker() string {
	if a.stale {
		return "STALE"
	}
	return "active"
}

func (a active) state() string { return cmp.Or(core.Str(a.status["state"]), "unknown") }

func (a active) label() string {
	s := a.status
	if s["state"] == "blocked" && core.At(s, "outcome", "key") == run.OutcomeKey(s) && core.At(s, "outcome", "value") == "done" {
		return "reported"
	}
	return a.state()
}

func flat(v any) string {
	s := strings.Join(strings.Fields(core.Str(v)), " ")
	if utf8.RuneCountInString(s) > 160 {
		return core.Clip(s, 159) + "…"
	}
	return s
}

func breakdown(rows []active) string {
	counts := map[string]int{}
	var states []string
	for _, row := range rows {
		label := row.label()
		if counts[label] == 0 {
			states = append(states, label)
		}
		counts[label]++
	}
	slices.SortStableFunc(states, func(a, b string) int { return counts[b] - counts[a] })
	for i, state := range states {
		states[i] = fmt.Sprintf("%s %d", state, counts[state])
	}
	return strings.Join(states, ", ")
}

const day = 24 * time.Hour

func (a active) print() {
	age := ""
	if a.idle >= day {
		age = fmt.Sprintf(" (inactive for %d days)", a.idle/day)
	}
	fmt.Printf("- [%s/%s] %s%s\n", a.marker(), a.label(), a.dir, age)
	if a.goal != "" {
		fmt.Println("  Goal:", a.goal)
	}
	if a.optional > 0 {
		fmt.Printf("  Optional checks (%d): %s %s\n", a.optional, self("session verify"), shell.Quote(a.dir))
	}
	if a.checks > 0 {
		fmt.Printf("  Required checks (%d): %s %s\n", a.checks, self("session verify"), shell.Quote(a.dir))
	}
	s := a.status
	summary, next := flat(s["summary"]), flat(s["next_action"])
	if a.state() == "blocked" {
		fmt.Println("  Reason:", cmp.Or(summary, "(none recorded)"))
		fmt.Println("  Next:", cmp.Or(next, "Read report.md and events.jsonl"))
		fmt.Printf("  To cancel: %s %s '<reason>' --expected-revision %d\n", self("session cancel"), shell.Quote(a.dir), core.Int(s["revision"], 0))
	} else if core.Truth(s["summary"]) {
		fmt.Println("  Status:", summary)
		if a.state() == "waiting" && core.Truth(s["next_action"]) {
			fmt.Println("  Next:", next)
		}
	}
}

func render(rows []active, p project, startup bool) {
	var here, quiet, acted, elsewhere []active
	old, stale := 0, 0
	for _, a := range rows {
		switch {
		case a.result != "":
			acted = append(acted, a)
		case run.Terminal(a.state()):
			continue
		case a.idle > 14*day:
			old++
		case !p.owns(a.dir, a.cwd):
			elsewhere = append(elsewhere, a)
		case a.idle > 3*day:
			quiet = append(quiet, a)
		default:
			here = append(here, a)
			if a.stale {
				stale++
			}
		}
	}
	details := len(here)+len(acted) > 0
	if len(here) > 0 {
		if startup {
			fmt.Printf("Unfinished sessions in the past 3 days: %d (%s, %d expired). Run rkit session for details.\n", len(here), breakdown(here), stale)
		} else {
			fmt.Printf("Recent work sessions: %d\n", len(here))
			for _, a := range here {
				a.print()
			}
		}
	}
	if len(acted) > 0 {
		fmt.Printf("Work sessions reconciled: %d\n", len(acted))
		for _, a := range acted {
			fmt.Printf("- [%s/%s] %s — %s\n", a.marker(), a.state(), a.dir, a.result)
		}
	}
	if startup {
		return
	}
	var lines []string
	if len(quiet) > 0 {
		lines = append(lines, fmt.Sprintf("Unfinished sessions last updated 3–14 days ago in this repo: %d (%s).", len(quiet), breakdown(quiet)))
	}
	if len(elsewhere) > 0 {
		lines = append(lines, fmt.Sprintf("Unfinished sessions in other repositories: %d (%s).", len(elsewhere), breakdown(elsewhere)))
	}
	if old > 0 {
		lines = append(lines, fmt.Sprintf("Sessions idle for at least 14 days: %d. Preview with %s --older-than-days 14. Add --apply to clean up.", old, self("session sweep")))
	}
	if !details && len(lines) > 0 {
		fmt.Println("[Work sessions]", strings.Join(lines, " "))
		return
	}
	for _, line := range lines {
		fmt.Println(line)
	}
}
