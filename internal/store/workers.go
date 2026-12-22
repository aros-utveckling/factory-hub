package store

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Worker is a machine that calls the server with a token (TQ-6).
type Worker struct {
	ID            int64
	Name          string
	Revoked       bool
	CreatedAt     string
	LastContactAt string
	Capabilities  []string
	ProjectIDs    []int64
	// What it said with its last claim (TQ-62): the kinds it asked for,
	// and why and until when it left others out.
	ClaimKinds  string
	KindsReason string
	KindsUntil  string
	Version     string // the version it last claimed with
	// What the human set for it. nil means empty: the default applies.
	PaceAhead *int
	CapWeek   *int
	Cap5h     *int
	// The usage it last read (E10). nil means never reported.
	UsageWeek   *int
	Usage5h     *int
	UsageReadAt string
}

// WorkerUsage is the usage a worker read, in whole percent, and when.
type WorkerUsage struct {
	Week     int
	FiveHour int
	ReadAt   string // stored time
}

func saveUsage(tx *sql.Tx, workerID int64, u *WorkerUsage) error {
	if u == nil {
		return nil
	}
	_, err := tx.Exec(`UPDATE workers SET usage_week = ?, usage_5h = ?, usage_read_at = ? WHERE id = ?`, u.Week, u.FiveHour, u.ReadAt, workerID)
	return err
}

// NoteWorker saves what a limit request says: the usage when given, and the
// reason and its end when a reason is given. Without a reason those are left
// alone; only a claim clears them. It never changes the kinds or version.
func (s *Store) NoteWorker(workerID int64, u *WorkerUsage, reason, until string) error {
	reason = strings.TrimSpace(reason)
	return s.write(func(tx *sql.Tx) error {
		if err := saveUsage(tx, workerID, u); err != nil {
			return err
		}
		if reason == "" {
			return nil
		}
		_, err := tx.Exec(`UPDATE workers SET kinds_reason = ?, kinds_until = ? WHERE id = ?`, reason, until, workerID)
		return err
	})
}

// HoldsBack says whether the worker's reason should be shown: there is one,
// and its end, if any, is after now.
func (s *Store) HoldsBack(w Worker) bool {
	if w.KindsReason == "" {
		return false
	}
	if w.KindsUntil == "" {
		return true
	}
	return ParseTime(w.KindsUntil).After(s.Now())
}

// Defaults for a worker's limits when its fields are empty.
const (
	DefaultPaceAhead = 25 // percentage points
	DefaultCapWeek   = 90 // percent
	DefaultCap5h     = 90 // percent
)

// WorkerLimits are the effective values, defaults filled in.
type WorkerLimits struct {
	PaceAhead int `json:"pace_ahead"`
	CapWeek   int `json:"cap_week"`
	Cap5h     int `json:"cap_5h"`
}

// Limits returns what applies to the worker now.
func (w Worker) Limits() WorkerLimits {
	pick := func(v *int, def int) int {
		if v == nil {
			return def
		}
		return *v
	}
	return WorkerLimits{PaceAhead: pick(w.PaceAhead, DefaultPaceAhead), CapWeek: pick(w.CapWeek, DefaultCapWeek), Cap5h: pick(w.Cap5h, DefaultCap5h)}
}

// SetWorkerLimits sets a worker's pace slack and caps from the submitted
// texts. An empty text clears the value. Nothing changes if any is invalid.
func (s *Store) SetWorkerLimits(workerID int64, paceAhead, capWeek, cap5h string) error {
	var problems []string
	parse := func(label, text string, lo int) any {
		text = strings.TrimSpace(text)
		if text == "" {
			return nil
		}
		n, err := strconv.Atoi(text)
		if err != nil || n < lo || n > 100 {
			problems = append(problems, fmt.Sprintf("%s must be a whole number from %d to 100", label, lo))
			return nil
		}
		return n
	}
	p := parse("pace slack", paceAhead, 0)
	cw := parse("weekly cap", capWeek, 1)
	c5 := parse("5-hour cap", cap5h, 1)
	if len(problems) > 0 {
		if _, err := s.Worker(workerID); err != nil {
			return err
		}
		return &ValidationError{Problems: problems}
	}
	return s.write(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE workers SET pace_ahead = ?, cap_week = ?, cap_5h = ? WHERE id = ?`, p, cw, c5, workerID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// newToken returns a fresh token and the hash that is stored for it. The
// token itself is never stored (TQ-6).
func newToken() (token, hash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	token = "fh_" + base64.RawURLEncoding.EncodeToString(b)
	return token, hashToken(token), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// CreateWorker adds a worker and returns its ID and token. The token is
// shown to the human once and cannot be read back.
func (s *Store) CreateWorker(name string) (int64, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, "", &ValidationError{Problems: []string{"name is required"}}
	}
	token, hash, err := newToken()
	if err != nil {
		return 0, "", err
	}
	var id int64
	err = s.write(func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO workers(name, token_hash, created_at) VALUES (?, ?, ?)`, name, hash, ts(s.Now()))
		if isUniqueViolation(err) {
			return &ValidationError{Problems: []string{fmt.Sprintf("a worker named %q exists", name)}}
		}
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	return id, token, err
}

// ReplaceToken gives a worker a new token. The old one stops working at
// once (TQ-7). It also gives a revoked worker a token again.
func (s *Store) ReplaceToken(workerID int64) (string, error) {
	token, hash, err := newToken()
	if err != nil {
		return "", err
	}
	err = s.write(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE workers SET token_hash = ? WHERE id = ?`, hash, workerID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
	return token, err
}

// RevokeToken removes a worker's token. Its requests fail at once.
func (s *Store) RevokeToken(workerID int64) error {
	return s.write(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE workers SET token_hash = NULL WHERE id = ?`, workerID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// WorkerByToken returns the worker a token belongs to and records the
// contact. ErrNotFound means the token is unknown or no longer valid.
func (s *Store) WorkerByToken(token string) (Worker, error) {
	if token == "" {
		return Worker{}, ErrNotFound
	}
	var id int64
	err := s.write(func(tx *sql.Tx) error {
		err := tx.QueryRow(`UPDATE workers SET last_contact_at = ? WHERE token_hash = ? RETURNING id`, ts(s.Now()), hashToken(token)).Scan(&id)
		if err == sql.ErrNoRows {
			return ErrNotFound
		}
		return err
	})
	if err != nil {
		return Worker{}, err
	}
	return s.Worker(id)
}

// Worker returns one worker with its capabilities and projects.
func (s *Store) Worker(id int64) (Worker, error) {
	ws, err := s.loadWorkers(id)
	if err != nil {
		return Worker{}, err
	}
	if len(ws) == 0 {
		return Worker{}, ErrNotFound
	}
	return ws[0], nil
}

// Workers returns all workers by name.
func (s *Store) Workers() ([]Worker, error) { return s.loadWorkers(0) }

func (s *Store) loadWorkers(id int64) ([]Worker, error) {
	rows, err := s.db.Query(`SELECT id, name, token_hash IS NULL, created_at, last_contact_at, claim_kinds, kinds_reason, kinds_until, version, pace_ahead, cap_week, cap_5h, usage_week, usage_5h, usage_read_at FROM workers WHERE ? = 0 OR id = ? ORDER BY name`, id, id)
	if err != nil {
		return nil, err
	}
	var out []Worker
	index := map[int64]int{}
	for rows.Next() {
		var w Worker
		if err := rows.Scan(&w.ID, &w.Name, &w.Revoked, &w.CreatedAt, &w.LastContactAt, &w.ClaimKinds, &w.KindsReason, &w.KindsUntil, &w.Version, &w.PaceAhead, &w.CapWeek, &w.Cap5h, &w.UsageWeek, &w.Usage5h, &w.UsageReadAt); err != nil {
			rows.Close()
			return nil, err
		}
		index[w.ID] = len(out)
		out = append(out, w)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	crows, err := s.db.Query(`SELECT worker_id, capability FROM worker_capabilities ORDER BY capability`)
	if err != nil {
		return nil, err
	}
	for crows.Next() {
		var wid int64
		var c string
		if err := crows.Scan(&wid, &c); err != nil {
			crows.Close()
			return nil, err
		}
		if i, ok := index[wid]; ok {
			out[i].Capabilities = append(out[i].Capabilities, c)
		}
	}
	crows.Close()

	prows, err := s.db.Query(`SELECT worker_id, project_id FROM worker_projects ORDER BY project_id`)
	if err != nil {
		return nil, err
	}
	defer prows.Close()
	for prows.Next() {
		var wid, pid int64
		if err := prows.Scan(&wid, &pid); err != nil {
			return nil, err
		}
		if i, ok := index[wid]; ok {
			out[i].ProjectIDs = append(out[i].ProjectIDs, pid)
		}
	}
	return out, prows.Err()
}

// SetWorkerAccess sets a worker's capabilities and projects (TQ-9). Every
// capability must be on the list (TQ-38). A project the worker is allocated
// to a session in cannot be removed.
func (s *Store) SetWorkerAccess(workerID int64, caps []string, projectIDs []int64) error {
	return s.write(func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM workers WHERE id = ?)`, workerID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		known, err := capabilityList(tx)
		if err != nil {
			return err
		}
		var problems []string
		for _, c := range caps {
			if !slices.Contains(known, c) {
				problems = append(problems, fmt.Sprintf("capability %q is not on the list", c))
			}
		}
		var allocated int64
		err = tx.QueryRow(`SELECT project_id FROM writing_sessions WHERE worker_id = ? AND closed_at IS NULL`, workerID).Scan(&allocated)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if allocated != 0 && !slices.Contains(projectIDs, allocated) {
			problems = append(problems, "the worker is allocated to an open session in a project being removed; close or move the session first")
		}
		if len(problems) > 0 {
			return &ValidationError{Problems: problems}
		}
		if _, err := tx.Exec(`DELETE FROM worker_capabilities WHERE worker_id = ?`, workerID); err != nil {
			return err
		}
		for _, c := range caps {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO worker_capabilities(worker_id, capability) VALUES (?, ?)`, workerID, c); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DELETE FROM worker_projects WHERE worker_id = ?`, workerID); err != nil {
			return err
		}
		for _, p := range projectIDs {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO worker_projects(worker_id, project_id) VALUES (?, ?)`, workerID, p); err != nil {
				return err
			}
		}
		return nil
	})
}

// Capabilities returns the list the human keeps (TQ-38).
func (s *Store) Capabilities() ([]string, error) { return capabilityList(s.db) }

func capabilityList(q querier) ([]string, error) {
	rows, err := q.Query(`SELECT name FROM capabilities ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// AddCapability adds a name to the capability list.
func (s *Store) AddCapability(name string) error {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return &ValidationError{Problems: []string{"capability name is required"}}
	}
	return s.write(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT OR IGNORE INTO capabilities(name) VALUES (?)`, name)
		return err
	})
}

// RemoveCapability removes a name from the list, unless a worker has it.
func (s *Store) RemoveCapability(name string) error {
	return s.write(func(tx *sql.Tx) error {
		var used bool
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM worker_capabilities WHERE capability = ?)`, name).Scan(&used); err != nil {
			return err
		}
		if used {
			return conflict(fmt.Sprintf("capability %q is in use by a worker", name))
		}
		_, err := tx.Exec(`DELETE FROM capabilities WHERE name = ?`, name)
		return err
	})
}
