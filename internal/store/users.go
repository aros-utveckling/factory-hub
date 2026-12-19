package store

import (
	"database/sql"
	"time"
)

// User is a cached homeauth identity, keyed by homeauth's numeric user ID
// (the "user_id" a verified service token carries). Access control itself
// lives entirely with homeauth now (POST /services/verify returns the roles
// that gate this app — see internal/auth and internal/web/login.go); this
// row is just local bookkeeping so the app's own domain tables have a stable
// user to key off of, plus enough metadata for basic observability.
type User struct {
	ID          int64  `json:"id"`
	Email       string `json:"email,omitempty"`
	CreatedAt   string `json:"created_at"`
	LastLoginAt string `json:"last_login_at,omitempty"`
}

// UpsertUser records a successful login: creates the row on first sight, or
// refreshes its email and last-login time on every one after. Only ever
// called right after homeauth has verified the (id, email) pair for us, so
// it's safe to trust and keep fresh — unlike a bare grant, there's no path
// here that lets a caller plant an email against an ID that isn't theirs.
func (s *Store) UpsertUser(id int64, email string) (User, error) {
	ts := now()
	// Under the write lock like every other write: a write beside it can
	// make another transaction, such as a worker's claim, fail as busy.
	err := s.write(func(tx *sql.Tx) error {
		_, err := tx.Exec(
			`INSERT INTO users(id, email, created_at, last_login_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET email = excluded.email, last_login_at = excluded.last_login_at`,
			id, email, ts, ts)
		return err
	})
	if err != nil {
		return User{}, err
	}
	u, _, err := s.FindUser(id)
	return u, err
}

// FindUser returns the user with the given ID, or ok=false if unknown.
func (s *Store) FindUser(id int64) (User, bool, error) {
	var u User
	err := s.db.QueryRow(`SELECT id, email, created_at, last_login_at FROM users WHERE id = ?`, id).
		Scan(&u.ID, &u.Email, &u.CreatedAt, &u.LastLoginAt)
	if err == sql.ErrNoRows {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, err
	}
	return u, true, nil
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }
