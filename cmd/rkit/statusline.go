package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

func object(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func number(v any) (float64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := n.Float64()
	return f, err == nil
}

func percentage(v float64) int {
	return int(math.Min(100, math.Max(0, v)))
}

func color(p int) string {
	switch {
	case p < 70:
		return "\x1b[32m"
	case p < 90:
		return "\x1b[33m"
	default:
		return "\x1b[31m"
	}
}

func remaining(minutes uint64) string {
	switch {
	case minutes >= 1440:
		return fmt.Sprintf("%dd%dh", minutes/1440, minutes%1440/60)
	case minutes >= 60:
		return fmt.Sprintf("%dh%02dm", minutes/60, minutes%60)
	default:
		return fmt.Sprintf("%dm", minutes)
	}
}

// Match Path::file_name without resolving ".." or following symlinks.
func directoryName(path string) string {
	for end := strings.TrimRight(path, "/"); end != ""; {
		i := strings.LastIndexByte(end, '/')
		switch name := end[i+1:]; name {
		case "..":
			return path
		case ".":
			if i < 0 {
				return path
			}
			end = strings.TrimRight(end[:i], "/")
		default:
			return name
		}
	}
	return path
}

func statusline(in io.Reader, out io.Writer, now func() time.Time) {
	data, err := io.ReadAll(in)
	var event map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err != nil || !utf8.Valid(data) || decoder.Decode(&event) != nil || event == nil || decoder.Decode(new(any)) != io.EOF {
		fmt.Fprintln(out, "claude")
		return
	}
	raw, ok := object(event["workspace"])["current_dir"]
	if !ok {
		raw = event["cwd"]
	}
	cwd, ok := raw.(string)
	if !ok {
		cwd, _ = os.Getwd()
	}
	model, ok := object(event["model"])["display_name"].(string)
	if !ok {
		model = "claude"
	}
	fmt.Fprintf(out, "[%s] %s", model, directoryName(cwd))
	if branch, err := git(cwd, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		fmt.Fprintf(out, " (%s)", strings.TrimSpace(string(branch)))
	}
	fmt.Fprintln(out)

	if used, ok := number(object(event["context_window"])["used_percentage"]); ok {
		p := percentage(used)
		fmt.Fprintf(out, "ctx %s%s%s\x1b[0m %d%%", color(p), strings.Repeat("█", p/10), strings.Repeat("░", 10-p/10), p)
	} else {
		fmt.Fprint(out, "ctx ░░░░░░░░░░ n/a")
	}
	if cost, ok := number(object(event["cost"])["total_cost_usd"]); ok {
		fmt.Fprintf(out, " | $%.2f", cost)
	}

	limits := object(event["rate_limits"])
	separator := " | "
	for _, window := range []struct{ key, label string }{{"five_hour", "5h"}, {"seven_day", "7d"}} {
		w := object(limits[window.key])
		used, ok := number(w["used_percentage"])
		if !ok {
			continue
		}
		p := percentage(used)
		fmt.Fprintf(out, "%s%s %s%d%%\x1b[0m", separator, window.label, color(p), p)
		separator = " "
		if reset, ok := number(w["resets_at"]); ok && p >= 80 {
			left := reset - float64(now().UnixNano())/1e9
			if left > 0 {
				fmt.Fprintf(out, " (%s)", remaining(uint64(left)/60))
			}
		}
	}
	fmt.Fprintln(out)
}
