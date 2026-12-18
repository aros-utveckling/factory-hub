package store

import (
	"fmt"
	"strings"
	"time"
	// The time zone names are in the binary, so a server without
	// /usr/share/zoneinfo knows them too (TQ-65).
	_ "time/tzdata"
)

// GetSetting returns the value for key, or ok=false when unset. App-level
// configuration lives in the settings table (not in config files) — see the
// package comment in db.go.
func (s *Store) GetSetting(key string) (value string, ok bool, err error) {
	return s.settings.Get(key)
}

// SetSetting inserts or overwrites the value for key.
func (s *Store) SetSetting(key, value string) error {
	return s.settings.Set(key, value)
}

// DefaultTimeZone is the time zone the UI shows times in until the human
// sets one (TQ-65).
const DefaultTimeZone = "Europe/Stockholm"

const timeZoneKey = "time_zone"

// TimeZone returns the time zone the UI shows times in (TQ-65).
func (s *Store) TimeZone() (*time.Location, error) {
	name, ok, err := s.GetSetting(timeZoneKey)
	if err != nil {
		return nil, err
	}
	if !ok || name == "" {
		name = DefaultTimeZone
	}
	return time.LoadLocation(name)
}

// SetTimeZone sets the time zone the UI shows times in. name is an IANA
// name such as Europe/Stockholm or UTC.
func (s *Store) SetTimeZone(name string) (*time.Location, error) {
	name = strings.TrimSpace(name)
	loc, err := time.LoadLocation(name)
	if name == "" || name == "Local" || err != nil {
		return nil, &ValidationError{Problems: []string{fmt.Sprintf("time zone %q is not known; use a name such as Europe/Stockholm or UTC", name)}}
	}
	return loc, s.SetSetting(timeZoneKey, name)
}
