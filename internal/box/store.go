package box

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
)

// MinPrefix is the shortest ID prefix accepted by lookups.
const MinPrefix = 4

// Errors returned by the store.
var (
	ErrNotFound     = errors.New("no such box")
	ErrLocked       = errors.New("box is running")
	ErrNewerSchema  = errors.New("box.json has a newer schema than this ai-box understands")
	ErrPrefixShort  = fmt.Errorf("box ID prefix must have at least %d characters", MinPrefix)
	ErrBoxIDInvalid = errors.New("invalid box ID")
)

// AmbiguousError is returned when a prefix matches several boxes.
type AmbiguousError struct {
	Prefix  string
	Matches []string
}

func (e *AmbiguousError) Error() string {
	return fmt.Sprintf("box ID prefix %q matches %d boxes", e.Prefix, len(e.Matches))
}

// Store keeps boxes under <data>/boxes.
type Store struct {
	// Root is the boxes folder, normally <data>/boxes.
	Root string
	// Now returns the current time. It defaults to time.Now.
	Now func() time.Time
}

// NewStore returns a store rooted at the given boxes folder.
func NewStore(root string) *Store { return &Store{Root: root, Now: time.Now} }

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Dir is the folder of the box with the given ID.
func (s *Store) Dir(id string) string { return filepath.Join(s.Root, id) }

// StateDir is the harness state folder of a box.
func (s *Store) StateDir(id string) string { return filepath.Join(s.Dir(id), "state") }

// WorkDir is the working folder of a blank box.
func (s *Store) WorkDir(id string) string { return filepath.Join(s.Dir(id), "work") }

func validID(id string) bool {
	_, err := uuid.Parse(id)
	return err == nil && !strings.ContainsAny(id, "/\\")
}

// Create stores a new box. It fills in the ID, schema and timestamps when
// they are unset, creates the box folder with its state folder, and returns
// the stored box.
func (s *Store) Create(b Box) (*Box, error) {
	if b.ID == "" {
		b.ID = uuid.NewString()
	}
	if !validID(b.ID) {
		return nil, ErrBoxIDInvalid
	}
	now := s.now()
	if b.CreatedAt.IsZero() {
		b.CreatedAt = now
	}
	if b.LastActiveAt.IsZero() {
		b.LastActiveAt = b.CreatedAt
	}
	b.Schema = CurrentSchema
	if b.TitleSource == "" {
		b.TitleSource = TitleFromHarness
	}
	if err := os.MkdirAll(s.Root, 0o755); err != nil {
		return nil, err
	}
	if err := os.Mkdir(s.Dir(b.ID), 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.StateDir(b.ID), 0o755); err != nil {
		return nil, err
	}
	if err := s.write(&b); err != nil {
		return nil, err
	}
	return &b, nil
}

// Load reads one box.
func (s *Store) Load(id string) (*Box, error) {
	if !validID(id) {
		return nil, ErrNotFound
	}
	data, err := os.ReadFile(filepath.Join(s.Dir(id), "box.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var b Box
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, fmt.Errorf("box %s: %w", id, err)
	}
	return &b, nil
}

// Save writes the box atomically. It refuses to write a box whose schema is
// newer than this build understands.
func (s *Store) Save(b *Box) error {
	if b.Schema > CurrentSchema {
		return ErrNewerSchema
	}
	b.Schema = CurrentSchema
	return s.write(b)
}

func (s *Store) write(b *Box) error {
	if b.Mounts == nil {
		b.Mounts = []Mount{}
	}
	if b.HarnessArgs == nil {
		b.HarnessArgs = []string{}
	}
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(s.Dir(b.ID), "box.json"), append(data, '\n'))
}

// Update loads the box, applies fn and saves it, while holding a lock that
// other processes take for their own updates. The launcher and the F1 menu
// both change box.json while a box runs, and this keeps their changes from
// overwriting each other.
func (s *Store) Update(id string, fn func(*Box)) (*Box, error) {
	if !validID(id) {
		return nil, ErrNotFound
	}
	f, err := os.OpenFile(filepath.Join(s.Dir(id), "update.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return nil, err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	b, err := s.Load(id)
	if err != nil {
		return nil, err
	}
	fn(b)
	if err := s.Save(b); err != nil {
		return nil, err
	}
	return b, nil
}

// Touch sets last_active_at to now and saves the box.
func (s *Store) Touch(b *Box) error {
	b.LastActiveAt = s.now()
	return s.Save(b)
}

// List returns all boxes, most recently active first. Folders without a
// readable box.json are skipped.
func (s *Store) List() ([]*Box, error) {
	entries, err := os.ReadDir(s.Root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var boxes []*Box
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		b, err := s.Load(e.Name())
		if err != nil {
			continue
		}
		boxes = append(boxes, b)
	}
	sort.SliceStable(boxes, func(i, j int) bool {
		if !boxes[i].LastActiveAt.Equal(boxes[j].LastActiveAt) {
			return boxes[i].LastActiveAt.After(boxes[j].LastActiveAt)
		}
		return boxes[i].ID < boxes[j].ID
	})
	return boxes, nil
}

// FindByPrefix returns the single box whose ID starts with prefix.
func (s *Store) FindByPrefix(prefix string) (*Box, error) {
	prefix = strings.ToLower(prefix)
	if len(prefix) < MinPrefix {
		return nil, ErrPrefixShort
	}
	all, err := s.List()
	if err != nil {
		return nil, err
	}
	var matches []*Box
	for _, b := range all {
		if strings.HasPrefix(b.ID, prefix) {
			matches = append(matches, b)
		}
	}
	switch len(matches) {
	case 0:
		return nil, ErrNotFound
	case 1:
		return matches[0], nil
	}
	ids := make([]string, len(matches))
	for i, m := range matches {
		ids[i] = m.ID
	}
	return nil, &AmbiguousError{Prefix: prefix, Matches: ids}
}

// Delete removes a box folder. The box must not be running.
func (s *Store) Delete(id string) error {
	if !validID(id) {
		return ErrNotFound
	}
	if s.IsRunning(id) {
		return ErrLocked
	}
	return os.RemoveAll(s.Dir(id))
}

// Lock is an exclusive hold on a box, kept for the life of the launcher.
type Lock struct{ f *os.File }

// Lock takes the box's lock without blocking. It fails with ErrLocked when
// another holder has it.
func (s *Store) Lock(id string) (*Lock, error) {
	if !validID(id) {
		return nil, ErrNotFound
	}
	if err := os.MkdirAll(s.Dir(id), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.Dir(id), "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, err
	}
	return &Lock{f: f}, nil
}

// Release drops the lock.
func (l *Lock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}

// IsRunning reports whether some process holds the box's lock. The lock is
// trusted over running.json, so a crashed launcher never makes a box look
// running.
func (s *Store) IsRunning(id string) bool {
	l, err := s.Lock(id)
	if err != nil {
		return errors.Is(err, ErrLocked)
	}
	l.Release()
	return false
}

// WriteRunning writes running.json.
func (s *Store) WriteRunning(id string, r Running) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(s.Dir(id), "running.json"), append(data, '\n'))
}

// ReadRunning reads running.json. It returns ok=false when the box is not
// running.
func (s *Store) ReadRunning(id string) (r Running, ok bool, err error) {
	if !s.IsRunning(id) {
		return Running{}, false, nil
	}
	data, err := os.ReadFile(filepath.Join(s.Dir(id), "running.json"))
	if errors.Is(err, os.ErrNotExist) {
		return Running{}, true, nil
	}
	if err != nil {
		return Running{}, false, err
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return Running{}, false, err
	}
	return r, true, nil
}

// ClearRunning removes running.json.
func (s *Store) ClearRunning(id string) error {
	err := os.Remove(filepath.Join(s.Dir(id), "running.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Chmod(name, 0o644); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

// StatusDir is the folder of a box's status file. It is mounted into the
// container, because a rename onto a file that is mounted by itself fails.
func (s *Store) StatusDir(id string) string { return filepath.Join(s.Dir(id), "status") }

// stealthEntry is the whole content of the box.json of a running stealth box.
type stealthEntry struct {
	Schema    int       `json:"schema"`
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Harness   string    `json:"harness"`
	Stealth   bool      `json:"stealth"`
}

// CreateStealthEntry makes the minimal entry that lets other programs see a
// running stealth box and its status. It holds the ID, the harness and the
// start time, and nothing else about the box.
func (s *Store) CreateStealthEntry(id, harness string) error {
	if !validID(id) {
		return ErrBoxIDInvalid
	}
	if err := os.MkdirAll(s.StatusDir(id), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(stealthEntry{
		Schema: CurrentSchema, ID: id, CreatedAt: s.now(), Harness: harness, Stealth: true,
	}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(s.Dir(id), "box.json"), append(data, '\n'))
}

// RemoveStealthEntry removes the whole folder of a stealth box.
func (s *Store) RemoveStealthEntry(id string) error {
	if !validID(id) {
		return ErrNotFound
	}
	return os.RemoveAll(s.Dir(id))
}
