// Package store owns all persistent state for factory-hub: one SQLite
// database holding the app's own users/roles, key-value settings, and (as
// features land) the app's domain tables. Unlike cmpy — whose patterns this
// app otherwise copies — there are no JSON config files: everything that
// survives a restart lives in this database. Only bootstrap settings that are
// needed before the DB can be opened (data dir, listen addresses, homeauth
// URL) come from env vars.
//
// The SQLite bootstrap (pragmas, embedded-migration runner) and the
// settings table live in github.com/aros-utveckling/house-app/store, shared
// with every house-style app — see that module's README for the line
// between it and this package.
package store

import (
	"database/sql"
	"embed"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aros-utveckling/factory-hub/internal/clock"
	house "github.com/aros-utveckling/house-app/store"
)

//go:embed schema/*.sql
var schemaFS embed.FS

// Store wraps the app database. All data access goes through its methods.
type Store struct {
	db       *sql.DB
	settings house.Settings
	clock    clock.Clock

	// wmu serialises this process's write transactions. SQLite allows one
	// writer at a time; taking the lock up front avoids busy errors when a
	// read transaction is upgraded. The unique indexes in the schema are
	// what actually guarantee "one lease per task" and "one open session".
	wmu sync.Mutex
}

// Open opens (or creates) <dataDir>/factory-hub.db, applies pragmas, and
// runs any pending schema migrations. The directory is created if missing.
// clk is the time source for leases and timeouts; nil means the wall clock.
func Open(dataDir string, clk clock.Clock) (*Store, error) {
	db, err := house.Open(dataDir, "factory-hub", schemaFS)
	if err != nil {
		return nil, err
	}
	if clk == nil {
		clk = clock.Real{}
	}
	return &Store{db: db, settings: house.Settings{DB: db}, clock: clk}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// Now is the store's current time.
func (s *Store) Now() time.Time { return s.clock.Now() }

// Sentinel errors for handlers to branch on.
var (
	ErrNotFound = errors.New("not found")
	// ErrConflict means the request is valid but the current state forbids
	// it, for example a second open session.
	ErrConflict = errors.New("conflict")
)

// ValidationError lists what is wrong with submitted data. Nothing was
// changed when it is returned.
type ValidationError struct {
	Problems []string
}

func (e *ValidationError) Error() string { return "invalid: " + strings.Join(e.Problems, "; ") }

// ConflictError is an ErrConflict with a reason for the human.
type ConflictError struct{ Reason string }

func (e *ConflictError) Error() string { return e.Reason }
func (e *ConflictError) Unwrap() error { return ErrConflict }

func conflict(reason string) error { return &ConflictError{Reason: reason} }

// querier is what helpers need from either *sql.DB or *sql.Tx.
type querier interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// write runs fn in one transaction, holding the write lock.
func (s *Store) write(fn func(tx *sql.Tx) error) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// tsLayout has a fixed width, so stored times sort as text.
const tsLayout = "2006-01-02T15:04:05.000Z"

func ts(t time.Time) string { return t.UTC().Format(tsLayout) }

// Stamp turns a time into the stored form.
func Stamp(t time.Time) string { return ts(t) }

// ParseTime reads a time stored by this package. It returns the zero time
// for an empty or broken value.
func ParseTime(v string) time.Time {
	t, err := time.Parse(tsLayout, v)
	if err != nil {
		return time.Time{}
	}
	return t
}

// isUniqueViolation reports whether err is SQLite refusing a duplicate in a
// unique index.
func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// Actor names who did something, as stored in history: "user:<id>",
// "worker:<id>" or "server".
func UserActor(id int64) string   { return "user:" + itoa(id) }
func WorkerActor(id int64) string { return "worker:" + itoa(id) }

const ServerActor = "server"

// SettingActor is who an automatic step approves as: the project's setting.
const SettingActor = "setting"

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// DB exposes the database for tests that check what is stored.
func (s *Store) DB() *sql.DB { return s.db }

// ExecLocked runs one statement under the store's write lock, for tests
// that change rows while a worker claims: a write outside the lock can
// make a claim's transaction fail as busy.
func (s *Store) ExecLocked(query string, args ...any) (sql.Result, error) {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.db.Exec(query, args...)
}
