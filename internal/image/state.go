package image

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// HarnessRecord is what images.json knows about one harness.
type HarnessRecord struct {
	// Version is the installed harness version.
	Version string `json:"version"`
	// Checked is when ai-box last found out the newest version and had
	// built it, or found that it was installed already.
	Checked time.Time `json:"checked"`
	// Attempted is when an update last failed, for example because the
	// network was down or the build broke.
	Attempted time.Time `json:"attempted,omitzero"`
}

// RetryAfter is how long a failed update waits before the next launch
// starts another one.
const RetryAfter = 6 * time.Hour

// UpdateDue reports whether a launch should start a background update of the
// harness. A harness that has no record gets its first build in the
// foreground, so it is not due here.
func (s *State) UpdateDue(harness string, now time.Time, interval time.Duration) bool {
	rec, ok := s.Harnesses[harness]
	if !ok || rec.Version == "" {
		return false
	}
	if now.Sub(rec.Checked) < interval {
		return false
	}
	return rec.Attempted.IsZero() || now.Sub(rec.Attempted) >= RetryAfter
}

// State is the content of images.json.
type State struct {
	Harnesses map[string]HarnessRecord `json:"harnesses"`
	// Tags lists the built tags of each repository, newest first.
	Tags map[string][]string `json:"tags"`
}

// LoadState reads images.json. A missing file gives an empty state.
func LoadState(path string) (*State, error) {
	st := &State{}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if err := json.Unmarshal(data, st); err != nil {
			return nil, err
		}
	}
	if st.Harnesses == nil {
		st.Harnesses = map[string]HarnessRecord{}
	}
	if st.Tags == nil {
		st.Tags = map[string][]string{}
	}
	return st, nil
}

// UpdateState loads images.json under a lock that every writer takes, applies
// fn and saves the result. The launcher and a background update both write
// the file.
func UpdateState(path string, fn func(*State)) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	st, err := LoadState(path)
	if err != nil {
		return err
	}
	fn(st)
	return st.Save(path)
}

// Save writes images.json atomically.
func (s *State) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".images-*")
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
	return os.Rename(tmp.Name(), path)
}

// Record notes a built tag as the newest of its repository. It returns the
// tags that are older than the two previous ones, which can be removed.
func (s *State) Record(repo, tag string, keepPrevious int) (prune []string) {
	list := []string{tag}
	for _, t := range s.Tags[repo] {
		if t != tag {
			list = append(list, t)
		}
	}
	if len(list) > keepPrevious+1 {
		prune = list[keepPrevious+1:]
		list = list[:keepPrevious+1]
	}
	s.Tags[repo] = list
	return prune
}
