package store

// ActorNames maps every actor string to a name for display: a user's email,
// a worker's name, or "server".
func (s *Store) ActorNames() (map[string]string, error) {
	out := map[string]string{ServerActor: "server", SettingActor: SettingName}
	rows, err := s.db.Query(`SELECT 'user:' || id, email FROM users UNION ALL SELECT 'worker:' || id, 'worker ' || name FROM workers`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// SettingName is how the project's setting is shown: it says that the step
// was automatic, so it never looks like the human's (R52).
const SettingName = "project setting (automatic)"
