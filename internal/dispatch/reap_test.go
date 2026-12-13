package dispatch

import (
	"testing"
	"time"
)

func TestReapBounds(t *testing.T) {
	for _, tt := range []struct {
		value         string
		seconds, idle int
	}{
		{" 7 ", 7, 7}, {"-1", 60, 0}, {"0", 1, 0}, {"invalid", 60, 30}, {"100000", 3600, 10080},
	} {
		t.Setenv("AI_HARNESS_REAPER_INTERVAL", tt.value)
		t.Setenv("AI_HARNESS_WORKER_IDLE_MINUTES", tt.value)
		if got := reapInterval(); got != time.Duration(tt.seconds)*time.Second {
			t.Errorf("%q interval = %v", tt.value, got)
		}
		if got := minutes("AI_HARNESS_WORKER_IDLE_MINUTES", 30, 7*24*60); got != tt.idle {
			t.Errorf("%q idle = %d", tt.value, got)
		}
	}
}

func TestReapEligibility(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	old := now.Add(-30 * time.Minute)
	for _, tt := range []struct {
		state    string
		report   bool
		request  any
		active   time.Time
		eligible bool
	}{
		{"completed", false, nil, old, false},
		{"completed", true, object{"outcome": "pending"}, old, false},
		{"completed", true, object{"outcome": "received"}, old, true},
		{"completed", true, nil, old.Add(time.Second), false},
		{"cancelled", false, nil, old, true},
		{"failed", true, nil, old, false},
		{"blocked", true, nil, old, false},
	} {
		s := object{"state": tt.state, "followup_request": tt.request, "updated_at": old.Format(time.RFC3339)}
		if reason := keepReason(s, tt.report, tt.active, now, 30); (reason == "") != tt.eligible {
			t.Errorf("%+v: %q", tt, reason)
		}
	}
}

func TestReapUsesRoleLifecycle(t *testing.T) {
	w := object{"role": "example", "write": false}
	if !timedWorker(nil, w) || timedWorker(object{"example": object{"lifecycle": "pr"}}, w) {
		t.Fatal("explicit PR lifecycle must override read-only default")
	}
	w["write"] = true
	if timedWorker(nil, w) || !timedWorker(object{"example": object{"lifecycle": "timed"}}, w) {
		t.Fatal("explicit timed lifecycle must override write default")
	}
}
