package pr

import (
	"ai-harness/internal/core"
	"regexp"
	"strings"
	"unicode/utf8"
)

var htmlComment = regexp.MustCompile("(?s)<!--.*?-->")
var titlePattern = regexp.MustCompile("\\*\\*(.+?)\\*\\*")
var devinMarker = regexp.MustCompile("(?s)<!--\\s*devin-review-comment\\s+(\\{.*?\\})\\s*-->")
var severity = map[rune]string{'🔴': "red", '🟠': "orange", '🟡': "yellow", '🟢': "green", '🔵': "blue", '⚪': "white"}

const devin = "devin-ai-integration"

func login(v any) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(str(v))), "[bot]")
}
func metadata(body string) object {
	meta := object{"bot": "devin"}
	matched := devinMarker.FindStringSubmatch(body)
	if matched == nil {
		return meta
	}
	raw, err := core.DecodeJSON([]byte(matched[1]))
	if err != nil || obj(raw) == nil {
		return meta
	}
	clean := strings.TrimSpace(htmlComment.ReplaceAllString(body, ""))
	first, _ := utf8.DecodeRuneInString(clean)
	meta["severity"] = nil
	if s, ok := severity[first]; ok {
		meta["severity"] = s
	}
	meta["title"] = nil
	if title := titlePattern.FindStringSubmatch(clean); title != nil {
		meta["title"] = strings.TrimSpace(title[1])
	}
	for _, k := range []string{"id", "kind", "file_path", "start_line", "end_line"} {
		meta[k] = obj(raw)[k]
	}
	return meta
}
func comment(raw object) object {
	author := at(raw, "author", "login")
	body := str(raw["body"])
	var meta object
	if login(author) == devin {
		meta = metadata(body)
	}
	return object{"id": raw["id"], "database_id": raw["databaseId"], "author": author,
		"is_bot": meta != nil || strings.HasSuffix(str(author), "[bot]"), "created_at": raw["createdAt"],
		"url": raw["url"], "body": body, "bot_meta": meta}
}
func thread(raw object, viewer string) object {
	comments := []object{}
	var last object
	for _, node := range array(at(raw, "comments", "nodes")) {
		if obj(node) == nil {
			continue
		}
		last = comment(obj(node))
		comments = append(comments, last)
	}
	for _, node := range array(at(raw, "lastComment", "nodes")) {
		newest := obj(node)
		if newest == nil {
			continue
		}
		if last == nil || str(last["id"]) != str(newest["id"]) {
			last = comment(newest)
			last["after_omitted_comments"] = true
			comments = append(comments, last)
		}
		break
	}
	resolved := raw["isResolved"] == true
	return object{"id": raw["id"], "is_resolved": resolved, "is_outdated": raw["isOutdated"] == true,
		"path": raw["path"], "line": raw["line"], "last_author": last["author"], "last_comment_id": last["id"],
		"unreplied": !resolved && login(last["author"]) != login(viewer), "comments": comments}
}
func threadSummary(thread object) object {
	var first object
	if comments, _ := thread["comments"].([]object); len(comments) > 0 {
		first = comments[0]
	}
	body := strings.Join(strings.Fields(htmlComment.ReplaceAllString(str(first["body"]), "")), " ")
	if utf8.RuneCountInString(body) > 300 {
		body = clip(body, 299) + "…"
	}
	result := object{"url": first["url"], "bot_meta": first["bot_meta"], "excerpt": body}
	for _, k := range []string{"id", "last_comment_id", "path", "line", "is_outdated", "last_author"} {
		result[k] = thread[k]
	}
	return result
}

type discussion struct {
	unread     []object
	fresh      [][2]any
	unresolved []any
}

func summarizeThreads(pr object, reported [][2]any) discussion {
	d := discussion{unread: []object{}, unresolved: []any{}}
	seen := map[string]bool{}
	for _, pair := range reported {
		seen[compact(pair)] = true
	}
	threads, _ := pr["threads"].([]object)
	for _, row := range threads {
		if row["unreplied"] == true {
			d.unread = append(d.unread, threadSummary(row))
			key := [2]any{row["id"], row["last_comment_id"]}
			if !seen[compact(key)] {
				d.fresh = append(d.fresh, key)
			}
		} else if row["is_resolved"] == false {
			d.unresolved = append(d.unresolved, row["id"])
		}
	}
	return d
}
