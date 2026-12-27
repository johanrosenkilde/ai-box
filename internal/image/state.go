package image

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// HarnessRecord is what images.json knows about one harness.
type HarnessRecord struct {
	// Version is the installed harness version.
	Version string `json:"version"`
	// Checked is when ai-box last asked for the newest version.
	Checked time.Time `json:"checked"`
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
