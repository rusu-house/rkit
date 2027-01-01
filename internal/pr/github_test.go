package pr

import (
	"path/filepath"
	"rkit/internal/core"
	"rkit/internal/testkit"
	"strings"
	"testing"
)

// Each response is selected by the cursor passed to gh. No network or
// developer credentials are needed, even when a page is missing.
func servePages(t *testing.T, first, next object) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	testkit.Command(t, filepath.Join(dir, "gh"), `#!/bin/sh
set -eu
case "$1 $2" in "api graphql") ;; *) exit 1;; esac
page=first
for arg do
 case "$arg" in
  cursor=next) page=next ;;
  cursor=*) exit 1 ;;
 esac
done
exec /bin/cat "$PATH/$page.json"
`)
	for name, page := range map[string]object{"first": first, "next": next} {
		file := filepath.Join(dir, name+".json")
		if err := core.AtomicJSON(file, object{"data": object{"viewer": object{"login": "me"}, "repository": page}}); err != nil {
			t.Fatal(err)
		}
	}
}

func connection(nodes []any, next string) object {
	return object{"nodes": nodes, "pageInfo": object{"hasNextPage": next != "", "endCursor": next}}
}

func TestReadReviewPages(t *testing.T) {
	page := func(head, base, next string, rows ...any) object {
		return object{"pullRequest": object{
			"state": "OPEN", "headRefOid": head, "baseRefOid": base,
			"reviewThreads": connection(rows, next),
		}}
	}
	topic := object{"id": "t1", "isResolved": false, "comments": object{"nodes": []any{
		object{"id": "first", "author": object{"login": "reader"}, "body": "question"},
	}}, "lastComment": object{"nodes": []any{object{"id": "last", "author": object{"login": "Me"}}}}}
	other := object{"id": "t2", "isResolved": false, "comments": object{"nodes": []any{object{"id": "c2", "author": object{"login": "reader"}}}}}
	first := page("head", "base", "next", topic)
	p := pull{number: "3"}
	t.Run("reply after omitted comments", func(t *testing.T) {
		servePages(t, first, page("head", "base", "", other))
		pr, err := p.reviews()
		if err != nil {
			t.Fatal(err)
		}
		d := summarizeThreads(pr.threads, nil)
		if len(d.unresolved) != 1 || d.unresolved[0] != "t1" || len(d.fresh) != 1 || d.fresh[0] != [2]any{"t2", "c2"} {
			t.Fatalf("replies across pages: %+v", d)
		}
	})
	for _, tc := range []struct {
		name    string
		second  object
		message string
	}{
		{"head moved", page("new", "base", "", other), "PR head changed"},
		{"base moved", page("head", "new", "", other), "PR head changed"},
		{"cursor repeated", page("head", "base", "next", other), "incomplete review pagination"},
		{"missing resolution", page("head", "base", "", object{"id": "missing"}), "missing viewer or reviewThreads"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			servePages(t, first, tc.second)
			if _, err := p.reviews(); err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("want %q, got %v", tc.message, err)
			}
		})
	}
}

func TestReadCheckPages(t *testing.T) {
	job := func(started, verdict string) object {
		return object{"__typename": "CheckRun", "name": "build", "startedAt": started, "status": "COMPLETED", "conclusion": verdict}
	}
	page := func(head, next string, rows ...any) object {
		return object{"object": object{"oid": head, "statusCheckRollup": object{"contexts": connection(rows, next)}}}
	}
	first := page("head", "next", job("01", "FAILURE"), job("02", "SUCCESS"))
	p := pull{number: "3"}
	for _, tc := range []struct {
		name  string
		retry object
		want  string
	}{
		{"undated failure", job("", "FAILURE"), "fail"},
		{"concurrent failure", job("02", "FAILURE"), "fail"},
		{"older failure", job("01", "FAILURE"), "pass"},
		{"later cancellation", job("03", "CANCELLED"), "cancel"},
		{"unknown conclusion", job("03", "UNKNOWN"), "pending"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			servePages(t, first, page("head", "", tc.retry))
			checks, err := p.checks("head")
			if err != nil || len(checks) != 1 || checks[0]["bucket"] != tc.want {
				t.Fatalf("want %s, got %v, %v", tc.want, checks, err)
			}
		})
	}
	for _, tc := range []struct {
		name    string
		second  object
		message string
	}{
		{"head moved", page("other", "", job("03", "SUCCESS")), "could not verify commit"},
		{"cursor repeated", first, "invalid check pagination cursor"},
		{"unknown check type", page("head", "", object{}), "unknown check context type"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			servePages(t, first, tc.second)
			if _, err := p.checks("head"); err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("want %q, got %v", tc.message, err)
			}
		})
	}
}

func TestChecksKeepSeparateJobs(t *testing.T) {
	build := func(event, app, verdict string) object {
		return object{
			"__typename": "CheckRun", "name": "test", "status": "COMPLETED", "conclusion": verdict, "startedAt": "03",
			"checkSuite": object{"app": object{"id": app}, "workflowRun": object{"workflow": object{"name": "ci"}, "event": event}},
		}
	}
	rows := []any{
		build("push", "A", "SUCCESS"),
		build("pull_request", "B", "SKIPPED"),
		build("pull_request", "A", "FAILURE"),
		object{"__typename": "StatusContext", "context": "test", "state": "PENDING", "createdAt": "01"},
	}
	servePages(t, object{"object": object{"oid": "head", "statusCheckRollup": object{"contexts": connection(rows, "")}}}, nil)
	checks, err := (pull{}).checks("head")
	if err != nil || len(checks) != 4 {
		t.Fatalf("distinct checks combined: %v, %v", checks, err)
	}
	for i, want := range []string{"fail", "skipping", "pass", "pending"} {
		if checks[i]["bucket"] != want {
			t.Fatalf("check %d: got %v, want %s", i, checks[i], want)
		}
	}
}

func openPull() object {
	return object{
		"state": "OPEN", "headRefName": "feature", "headRefOid": "abc",
		"baseRefName": "main", "baseRefOid": "base", "isDraft": false,
		"isCrossRepository": false, "mergeable": "MERGEABLE", "mergeStateStatus": "CLEAN",
		"reviewDecision": nil, "reviewRequests": object{"totalCount": 0},
		"reviews":       object{"nodes": []any{}, "pageInfo": object{"hasPreviousPage": false}},
		"reviewThreads": connection([]any{}, ""),
	}
}

func readPull(t *testing.T, raw object) *pullSnapshot {
	t.Helper()
	servePages(t, object{"pullRequest": raw}, nil)
	pr, err := (pull{number: "3"}).reviews()
	if err != nil {
		t.Fatal(err)
	}
	return pr
}
