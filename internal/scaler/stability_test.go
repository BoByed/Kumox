package scaler

import (
	"testing"
	"time"
)

func TestStabilityCooldown(t *testing.T) {
	current := time.Date(2026, 11, 30, 19, 0, 0, 0, time.UTC)
	tr := NewStabilityTracker()
	tr.now = func() time.Time { return current }

	cooldown := 2 * time.Minute
	if tr.IsInCooldown(cooldown) {
		t.Fatal("expected no cooldown before any scale action")
	}

	tr.RecordScaleAction()
	if !tr.IsInCooldown(cooldown) {
		t.Fatal("expected cooldown immediately after scale action")
	}
	if rem := tr.CooldownRemaining(cooldown); rem != 2*time.Minute {
		t.Fatalf("expected 2m remaining, got %v", rem)
	}

	current = current.Add(90 * time.Second)
	if rem := tr.CooldownRemaining(cooldown); rem != 30*time.Second {
		t.Fatalf("expected 30s remaining, got %v", rem)
	}

	current = current.Add(30 * time.Second)
	if tr.IsInCooldown(cooldown) {
		t.Fatal("expected cooldown to expire after full duration")
	}
}

func TestStabilityScaleDownWindow(t *testing.T) {
	current := time.Date(2026, 11, 30, 19, 0, 0, 0, time.UTC)
	tr := NewStabilityTracker()
	tr.now = func() time.Time { return current }

	window := 3 * time.Minute
	if tr.IsScaleDownStable(window) {
		t.Fatal("expected not stable before low load is recorded")
	}

	tr.RecordLowLoad()
	current = current.Add(2 * time.Minute)
	tr.RecordLowLoad() // should keep original start timestamp
	if tr.IsScaleDownStable(window) {
		t.Fatal("expected not stable at 2m (< 3m window)")
	}

	current = current.Add(1 * time.Minute)
	if !tr.IsScaleDownStable(window) {
		t.Fatal("expected stable at 3m")
	}

	tr.ResetLowLoad()
	if tr.LowLoadDuration() != 0 || tr.IsScaleDownStable(window) {
		t.Fatal("expected low-load timer reset to clear stability")
	}
}
