package review

import "testing"

func TestReviewRecommendations(t *testing.T) {
	for _, tc := range []struct {
		required   any
		small      bool
		risk, team string
	}{
		{false, true, "minor", "single"},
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
