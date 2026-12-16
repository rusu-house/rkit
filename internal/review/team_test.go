package review

import (
	"path/filepath"
	"rkit/internal/core"
	"testing"
)

func TestReviewRecommendations(t *testing.T) {
	for _, tc := range []struct {
		required   any
		small      bool
		risk, team string
	}{

		{false, false, "standard", "configured"},
		{true, true, "high", "configured"},
		{nil, false, "high", "configured"},
	} {
		got := recommendations(object{"required": tc.required}, tc.small)
		if got["risk"] != tc.risk || got["delivery_review"] != tc.team {
			t.Fatal(got)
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

func TestAssessmentFollowsSelection(t *testing.T) {
	t.Parallel()
	s := teamFixture(t, `"codex","claude"`)
	s.commit(t, "small")
	for _, tc := range []struct{ selection, team, models string }{
		{"", "configured", "configured"},
		{`"review_selection":"all",`, "configured", "configured"},
		{`"review_selection":"one-or-all",`, "single", "skip"},
	} {
		write(t, filepath.Join(s.root, "cfg.json"), `{`+tc.selection+`"workers":{"reviewers":["codex","claude"]}}`)
		out := s.review(t, 0, "assess", "--base", "origin/main")
		got := core.Obj(core.Obj(decode(t, out))["recommendations"])
		if got["risk"] != "minor" || got["delivery_review"] != tc.team || got["multiple_models"] != tc.models {
			t.Fatal(tc, out)
		}
	}
}
