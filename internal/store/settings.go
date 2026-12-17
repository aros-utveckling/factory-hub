package store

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
