package worker

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// What the worker keeps on disk, in its folder's state/ (WK-9, WK-21).
const (
	pendingFile = "report.json"
	pauseFile   = "pause.json"
	usageFile   = "usage.json"
)

// pending is a finished report that the hub has not yet taken, with what
// is needed to let Claude correct it (WK-9, WK-10).
type pending struct {
	RunID       int64           `json:"run_id"`
	ProjectID   int64           `json:"project_id"`
	ProjectName string          `json:"project_name"`
	Kind        string          `json:"kind,omitempty"` // empty means write (saved by 0.1.0)
	Session     string          `json:"session"`
	Corrections int             `json:"corrections"`
	Report      json.RawMessage `json:"report"`
	// refusedComments are comments the hub wants answered first (WK-45).
	refusedComments []ClaimComment
}

// pause says that no AI task may start before Until (WK-20, WK-21).
type pause struct {
	Until  time.Time `json:"until"`
	Reason string    `json:"reason"`
	// Shown is true once a give back told the human about the pause.
	Shown bool `json:"shown"`
}

// usageState is the last usage read from Claude (WK-17).
type usageState struct {
	Usage *Usage `json:"usage"`
}

func (w *Worker) statePath(name string) string { return filepath.Join(w.cfg.Dir, "state", name) }

// save writes v whole or not at all: to a temporary file, then renamed.
func (w *Worker) save(name string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	path := w.statePath(name)
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// load reads name into v. It returns false when the file does not exist.
func (w *Worker) load(name string, v any) (bool, error) {
	b, err := os.ReadFile(w.statePath(name))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(b, v)
}

func (w *Worker) remove(name string) error {
	err := os.Remove(w.statePath(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
