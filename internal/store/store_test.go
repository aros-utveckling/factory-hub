package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestOpenMigratesAndIsIdempotent(t *testing.T) {
	entries, err := schemaFS.ReadDir("schema")
	if err != nil {
		t.Fatalf("read embedded schema dir: %v", err)
	}
	want := len(entries)

	dir := t.TempDir()
	s, err := Open(dir, nil)
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM schema_version`).Scan(&n); err != nil {
		t.Fatalf("count schema_version: %v", err)
	}
	if n != want {
		t.Fatalf("schema_version rows = %d, want %d", n, want)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopening the same database must not re-apply migrations.
	s2, err := Open(dir, nil)
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}
	defer s2.Close()
	if err := s2.db.QueryRow(`SELECT COUNT(*) FROM schema_version`).Scan(&n); err != nil {
		t.Fatalf("count schema_version after reopen: %v", err)
	}
	if n != want {
		t.Fatalf("schema_version rows after reopen = %d, want %d", n, want)
	}
	if _, err := filepath.Glob(filepath.Join(dir, "factory-hub.db")); err != nil {
		t.Fatalf("db file: %v", err)
	}
}

func TestUpsertUser(t *testing.T) {
	s := openTestStore(t)

	if _, ok, err := s.FindUser(42); err != nil || ok {
		t.Fatalf("FindUser before any login: ok=%v err=%v", ok, err)
	}

	u, err := s.UpsertUser(42, "a@example.com")
	if err != nil {
		t.Fatalf("UpsertUser: %v", err)
	}
	if u.Email != "a@example.com" || u.CreatedAt == "" || u.LastLoginAt == "" {
		t.Fatalf("unexpected new user: %+v", u)
	}
	firstCreatedAt := u.CreatedAt

	// A later login refreshes email and last-login time, but never the
	// original created_at.
	u2, err := s.UpsertUser(42, "renamed@example.com")
	if err != nil {
		t.Fatalf("second UpsertUser: %v", err)
	}
	if u2.Email != "renamed@example.com" {
		t.Fatalf("email not refreshed: %+v", u2)
	}
	if u2.CreatedAt != firstCreatedAt {
		t.Fatalf("created_at changed: %q -> %q", firstCreatedAt, u2.CreatedAt)
	}

	if got, ok, err := s.FindUser(42); err != nil || !ok || got.Email != "renamed@example.com" {
		t.Fatalf("FindUser after upsert: %+v ok=%v err=%v", got, ok, err)
	}
}

func TestSettings(t *testing.T) {
	s := openTestStore(t)

	if _, ok, err := s.GetSetting("theme"); err != nil || ok {
		t.Fatalf("unset GetSetting: ok=%v err=%v", ok, err)
	}
	if err := s.SetSetting("theme", "dark"); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	if v, ok, _ := s.GetSetting("theme"); !ok || v != "dark" {
		t.Fatalf("GetSetting = %q, %v", v, ok)
	}
	if err := s.SetSetting("theme", "light"); err != nil {
		t.Fatalf("overwrite SetSetting: %v", err)
	}
	if v, _, _ := s.GetSetting("theme"); v != "light" {
		t.Fatalf("GetSetting after overwrite = %q", v)
	}
}

// Sign-ins write under the store's lock: many of them beside write
// transactions that read before they write, as a worker's claim does,
// make none of those transactions fail as busy.
func TestUpsertUserBesideWrites(t *testing.T) {
	s := openTestStore(t)
	if _, err := s.UpsertUser(1, "a@example.com"); err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 400)
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			_, err := s.UpsertUser(int64(i%5+1), "a@example.com")
			errs <- err
		}(i)
		go func() {
			defer wg.Done()
			errs <- s.write(func(tx *sql.Tx) error {
				var n int
				if err := tx.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
					return err
				}
				time.Sleep(time.Millisecond)
				_, err := tx.Exec(`UPDATE users SET last_login_at = last_login_at WHERE id = 1`)
				return err
			})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestWorkerLimitsStore(t *testing.T) {
	s := openTestStore(t)
	id, _, err := s.CreateWorker("w")
	if err != nil {
		t.Fatal(err)
	}
	w, _ := s.Worker(id)
	if w.PaceAhead != nil || w.Limits() != (WorkerLimits{25, 90, 90}) {
		t.Fatalf("new worker: %+v", w)
	}
	if err := s.SetWorkerLimits(id, "0", " 100 ", "1"); err != nil {
		t.Fatal(err)
	}
	w, _ = s.Worker(id)
	if w.PaceAhead == nil || w.Limits() != (WorkerLimits{0, 100, 1}) {
		t.Fatalf("saved: %+v", w.Limits())
	}
	var verr *ValidationError
	err = s.SetWorkerLimits(id, "101", "x", "50")
	if !errors.As(err, &verr) || len(verr.Problems) != 2 {
		t.Fatalf("want two problems, got %v", err)
	}
	w, _ = s.Worker(id)
	if w.Limits() != (WorkerLimits{0, 100, 1}) {
		t.Fatalf("changed on error: %+v", w.Limits())
	}
	if err := s.SetWorkerLimits(id, "", "", ""); err != nil {
		t.Fatal(err)
	}
	w, _ = s.Worker(id)
	if w.PaceAhead != nil || w.CapWeek != nil || w.Cap5h != nil {
		t.Fatalf("not cleared: %+v", w)
	}
	if err := s.SetWorkerLimits(999, "1", "", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
	if err := s.SetWorkerLimits(999, "x", "", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown invalid: %v", err)
	}
}
