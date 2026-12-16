package review

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewRecommendations(t *testing.T) {
	for _, tc := range []struct{ reason, risk, team string }{
		{"routine", "minor", "single"},
		{"unclassified", "standard", "single"},
		{"deletion", "standard", "single"},
		{"protected", "high", "all"},
		{"unverified", "high", "all"},
		{"", "high", "all"},
	} {
		got := recommendations(object{"reason": tc.reason})
		if got["risk"] != tc.risk || got["delivery_review"] != tc.team {
			t.Error(tc.reason, got)
		}
	}
}

func TestSameSecondReviewOrder(t *testing.T) {
	first := reviewRun{dir: "review-z", spec: object{"created_at": "2026-10-01T12:00:00Z"}, trigger: object{"requested_at": "2026-10-01T12:00:00.001000000Z"}}
	next := reviewRun{dir: "review-a", spec: first.spec, trigger: object{"requested_at": "2026-10-01T12:00:00.002000000Z"}}
	if laterReview(first, next) || !laterReview(next, first) {
		t.Fatal("same-second order")
	}
}

func TestAssessProtectedAfterSymlink(t *testing.T) {
	t.Parallel()
	s := shipFixture(t)
	if err := os.Symlink("sample.txt", filepath.Join(s.repo, "a-link")); err != nil {
		t.Fatal(err)
	}
	s.git(t, "add", "a-link")
	s.commitFile(t, "release.txt", "changed\n")
	out := s.review(t, 1, "assess", "--base", "origin/main")
	if !strings.Contains(out, `"reason":"protected"`) {
		t.Fatal(out)
	}
}
