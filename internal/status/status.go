// Package status keeps the harness status file that other programs read. The
// file has one format for every harness (design section 3.4).
package status

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// States.
const (
	Busy    = "busy"
	Idle    = "idle"
	Stopped = "stopped"
	Unknown = "unknown"
)

// StaleAfter is how old "checked" may be before the box counts as stopped.
const StaleAfter = 30 * time.Second

// FileName is the name of the status file inside the status folder.
const FileName = "status.json"

// Status is the content of status.json.
type Status struct {
	State   string    `json:"state"`
	Since   time.Time `json:"since"`
	Checked time.Time `json:"checked"`
	Session string    `json:"session"`
}

// Read reads the status file of a status folder. ok is false when there is
// none.
func Read(dir string) (st Status, ok bool, err error) {
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if errors.Is(err, os.ErrNotExist) {
		return Status{}, false, nil
	}
	if err != nil {
		return Status{}, false, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return Status{}, false, err
	}
	return st, true, nil
}

// Write replaces the status file through a temporary file and a rename.
func Write(dir string, st Status) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".status-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, FileName))
}

// Effective is the state that a reader should report. A box whose lock is
// free, or whose heartbeat is stale, is stopped whatever the file says.
func Effective(st Status, hasFile, running bool, now time.Time) string {
	if !running || (hasFile && now.Sub(st.Checked) > StaleAfter) {
		return Stopped
	}
	if !hasFile || st.State == "" {
		return Unknown
	}
	return st.State
}
