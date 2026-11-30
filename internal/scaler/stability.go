package scaler

import (
	"sync"
	"time"
)

// StabilityTracker enforces cooldown periods and scale-down stabilization windows
// to prevent oscillation / thrashing.
type StabilityTracker struct {
	mu           sync.Mutex
	lastScaleAt  time.Time
	lowLoadSince time.Time
	now          func() time.Time
}

// NewStabilityTracker creates a StabilityTracker using the system clock.
func NewStabilityTracker() *StabilityTracker {
	return &StabilityTracker{
		now: time.Now,
	}
}

// RecordScaleAction updates the last scale timestamp and clears any active low-load window.
func (s *StabilityTracker) RecordScaleAction() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastScaleAt = s.now()
	s.lowLoadSince = time.Time{}
}

// IsInCooldown reports whether the cooldown period after the last scale action is still active.
func (s *StabilityTracker) IsInCooldown(period time.Duration) bool {
	return s.CooldownRemaining(period) > 0
}

// CooldownRemaining returns the remaining cooldown time, or 0 if not in cooldown.
func (s *StabilityTracker) CooldownRemaining(period time.Duration) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.lastScaleAt.IsZero() || period <= 0 {
		return 0
	}
	elapsed := s.now().Sub(s.lastScaleAt)
	if elapsed >= period {
		return 0
	}
	return period - elapsed
}

// RecordLowLoad marks the beginning of a low-load period if not already started.
func (s *StabilityTracker) RecordLowLoad() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.lowLoadSince.IsZero() {
		s.lowLoadSince = s.now()
	}
}

// ResetLowLoad clears the low-load timer when utilization rises above scale-down thresholds.
func (s *StabilityTracker) ResetLowLoad() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lowLoadSince = time.Time{}
}

// LowLoadDuration returns how long the cluster has continuously remained below scale-down thresholds.
func (s *StabilityTracker) LowLoadDuration() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.lowLoadSince.IsZero() {
		return 0
	}
	d := s.now().Sub(s.lowLoadSince)
	if d < 0 {
		return 0
	}
	return d
}

// IsScaleDownStable reports whether continuous low load has lasted at least window.
func (s *StabilityTracker) IsScaleDownStable(window time.Duration) bool {
	if window <= 0 {
		return true
	}
	return s.LowLoadDuration() >= window
}
