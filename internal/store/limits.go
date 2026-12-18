package store

import (
	"strconv"
	"time"
)

// Settings keys the human changes on the settings page.
const (
	settingLeaseMinutes       = "lease_minutes"
	settingAttemptLimit       = "attempt_limit"
	settingSessionIdleMinutes = "session_idle_minutes"
	settingRoundLimit         = "round_limit"
)

// Limits are the times and counts that drive leases and sessions.
type Limits struct {
	LeaseLength  time.Duration // TQ-13, TQ-33
	AttemptLimit int           // TQ-33
	SessionIdle  time.Duration // RQ-26
	RoundLimit   int           // TQ-57
}

// DefaultLimits apply until the human changes them.
var DefaultLimits = Limits{LeaseLength: 15 * time.Minute, AttemptLimit: 3, SessionIdle: 30 * time.Minute, RoundLimit: 5}

// Limits reads the current limits, falling back to the defaults.
func (s *Store) Limits() (Limits, error) {
	l := DefaultLimits
	read := func(key string, def int) (int, error) {
		v, ok, err := s.GetSetting(key)
		if err != nil || !ok {
			return def, err
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return def, nil
		}
		return n, nil
	}
	m, err := read(settingLeaseMinutes, int(l.LeaseLength/time.Minute))
	if err != nil {
		return l, err
	}
	l.LeaseLength = time.Duration(m) * time.Minute
	if l.AttemptLimit, err = read(settingAttemptLimit, l.AttemptLimit); err != nil {
		return l, err
	}
	if m, err = read(settingSessionIdleMinutes, int(l.SessionIdle/time.Minute)); err != nil {
		return l, err
	}
	l.SessionIdle = time.Duration(m) * time.Minute
	if l.RoundLimit, err = read(settingRoundLimit, l.RoundLimit); err != nil {
		return l, err
	}
	return l, nil
}

// SetRoundLimit saves the number of breakdown rounds an epic gets (TQ-57).
func (s *Store) SetRoundLimit(n int) error {
	if n < 1 {
		return &ValidationError{Problems: []string{"round limit must be at least 1"}}
	}
	return s.SetSetting(settingRoundLimit, strconv.Itoa(n))
}

// SetLimits saves new limits. Each must be at least 1 (minute or attempt).
func (s *Store) SetLimits(leaseMinutes, attemptLimit, idleMinutes int) error {
	var problems []string
	if leaseMinutes < 1 {
		problems = append(problems, "lease length must be at least 1 minute")
	}
	if attemptLimit < 1 {
		problems = append(problems, "attempt limit must be at least 1")
	}
	if idleMinutes < 1 {
		problems = append(problems, "session idle time must be at least 1 minute")
	}
	if len(problems) > 0 {
		return &ValidationError{Problems: problems}
	}
	for key, v := range map[string]int{
		settingLeaseMinutes:       leaseMinutes,
		settingAttemptLimit:       attemptLimit,
		settingSessionIdleMinutes: idleMinutes,
	} {
		if err := s.SetSetting(key, strconv.Itoa(v)); err != nil {
			return err
		}
	}
	return nil
}
