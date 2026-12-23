package store

// ActorNames maps every actor string to a name for display: a user's email,
// a worker's name, or "server".
func (s *Store) ActorNames() (map[string]string, error) {
	out := map[string]string{ServerActor: "server", SettingActor: "project setting"}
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
