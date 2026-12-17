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

	house "github.com/aros-utveckling/house-app/store"
)

//go:embed schema/*.sql
var schemaFS embed.FS

// Store wraps the app database. All data access goes through its methods.
type Store struct {
	db       *sql.DB
	settings house.Settings
}

// Open opens (or creates) <dataDir>/factory-hub.db, applies pragmas, and
// runs any pending schema migrations. The directory is created if missing.
func Open(dataDir string) (*Store, error) {
	db, err := house.Open(dataDir, "factory-hub", schemaFS)
	if err != nil {
		return nil, err
	}
	return &Store{db: db, settings: house.Settings{DB: db}}, nil
}

func (s *Store) Close() error { return s.db.Close() }
