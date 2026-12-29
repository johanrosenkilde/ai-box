package box

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s := NewStore(filepath.Join(t.TempDir(), "boxes"))
	s.Now = func() time.Time { return time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC) }
	return s
}

func sample() Box {
	return Box{
		Harness:     "claude",
		Profile:     "default",
		Title:       "Fix tmux paste",
		TitleSource: TitleFromHarness,
		Primary:     Mount{Host: "/Users/test/x", Box: "/work/x", Mode: ModeRW},
		Mounts:      []Mount{{Host: "/Users/test/lib", Box: "/work/lib", Mode: ModeRO}},
		HarnessArgs: []string{"--foo"},
		SessionID:   "2177d471-b1d7-457f-8cd9-bcb7654d1642",
	}
}

func TestRoundTrip(t *testing.T) {
	s := newStore(t)
	created, err := s.Create(sample())
	if err != nil {
		t.Fatal(err)
	}
	if created.Schema != CurrentSchema || created.ID == "" || created.CreatedAt.IsZero() {
		t.Fatalf("defaults not filled: %+v", created)
	}
	got, err := s.Load(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, created) {
		t.Fatalf("round trip differs:\n got %+v\nwant %+v", got, created)
	}
	if _, err := os.Stat(s.StateDir(created.ID)); err != nil {
		t.Fatalf("state dir missing: %v", err)
	}
	got.Title = "Other"
	if err := s.Save(got); err != nil {
		t.Fatal(err)
	}
	again, _ := s.Load(created.ID)
	if again.Title != "Other" {
		t.Fatalf("save not persisted")
	}
	entries, _ := os.ReadDir(s.Dir(created.ID))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file %s", e.Name())
		}
	}
}

func TestEmptyListsSerialiseAsArrays(t *testing.T) {
	s := newStore(t)
	b, _ := s.Create(Box{Harness: "claude", Primary: Mount{Host: "/a", Box: "/work/a", Mode: ModeRW}})
	data, _ := os.ReadFile(filepath.Join(s.Dir(b.ID), "box.json"))
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["mounts"].([]any); !ok {
		t.Fatalf("mounts is %T, want array", raw["mounts"])
	}
	if raw["imported_from"] != nil {
		t.Fatalf("imported_from should be null")
	}
}

func TestNewerSchemaRefusesWrite(t *testing.T) {
	s := newStore(t)
	b, _ := s.Create(sample())
	path := filepath.Join(s.Dir(b.ID), "box.json")
	data, _ := os.ReadFile(path)
	var raw map[string]any
	json.Unmarshal(data, &raw)
	raw["schema"] = CurrentSchema + 1
	data, _ = json.Marshal(raw)
	os.WriteFile(path, data, 0o644)

	loaded, err := s.Load(b.ID)
	if err != nil {
		t.Fatalf("reading a newer schema should work: %v", err)
	}
	if err := s.Save(loaded); !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("Save err = %v, want ErrNewerSchema", err)
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(data) {
		t.Fatalf("file was modified")
	}
}

func TestListOrder(t *testing.T) {
	s := newStore(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var ids []string
	for i, d := range []time.Duration{2 * time.Hour, 5 * time.Hour, 1 * time.Hour} {
		b := sample()
		b.LastActiveAt = base.Add(d)
		b.Title = string(rune('a' + i))
		c, err := s.Create(b)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, c.ID)
	}
	os.Mkdir(filepath.Join(s.Root, "junk"), 0o755)
	list, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{ids[1], ids[0], ids[2]}
	var got []string
	for _, b := range list {
		got = append(got, b.ID)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

func TestListEmptyStore(t *testing.T) {
	s := newStore(t)
	list, err := s.List()
	if err != nil || len(list) != 0 {
		t.Fatalf("list = %v, err = %v", list, err)
	}
}

func TestLockExclusive(t *testing.T) {
	s := newStore(t)
	b, _ := s.Create(sample())
	l1, err := s.Lock(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lock(b.ID); !errors.Is(err, ErrLocked) {
		t.Fatalf("second lock err = %v, want ErrLocked", err)
	}
	if !s.IsRunning(b.ID) {
		t.Fatalf("held lock should read as running")
	}
	if err := s.Delete(b.ID); !errors.Is(err, ErrLocked) {
		t.Fatalf("delete of running box err = %v", err)
	}
	l1.Release()
	if s.IsRunning(b.ID) {
		t.Fatalf("released lock should not read as running")
	}
	l2, err := s.Lock(b.ID)
	if err != nil {
		t.Fatalf("relock after release: %v", err)
	}
	l2.Release()
}

func TestStaleRunningFileIsNotRunning(t *testing.T) {
	s := newStore(t)
	b, _ := s.Create(sample())
	if err := s.WriteRunning(b.ID, Running{PID: 999999, Container: "c", Profile: "default"}); err != nil {
		t.Fatal(err)
	}
	if s.IsRunning(b.ID) {
		t.Fatalf("stale running.json must not make the box look running")
	}
	if _, ok, _ := s.ReadRunning(b.ID); ok {
		t.Fatalf("ReadRunning should report not running")
	}
	l, _ := s.Lock(b.ID)
	defer l.Release()
	r, ok, err := s.ReadRunning(b.ID)
	if err != nil || !ok || r.Container != "c" {
		t.Fatalf("ReadRunning = %+v %v %v", r, ok, err)
	}
	if err := s.ClearRunning(b.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.ClearRunning(b.ID); err != nil {
		t.Fatalf("clearing twice: %v", err)
	}
}

func TestPrefixLookup(t *testing.T) {
	s := newStore(t)
	mk := func(id string) {
		b := sample()
		b.ID = id
		if _, err := s.Create(b); err != nil {
			t.Fatal(err)
		}
	}
	mk("aaaa1111-0000-4000-8000-000000000001")
	mk("aaaa2222-0000-4000-8000-000000000002")
	mk("bbbb1111-0000-4000-8000-000000000003")

	if _, err := s.FindByPrefix("cccc"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("zero matches err = %v", err)
	}
	b, err := s.FindByPrefix("bbbb")
	if err != nil || b.ID != "bbbb1111-0000-4000-8000-000000000003" {
		t.Fatalf("one match = %v, %v", b, err)
	}
	_, err = s.FindByPrefix("aaaa")
	var amb *AmbiguousError
	if !errors.As(err, &amb) || len(amb.Matches) != 2 {
		t.Fatalf("several matches err = %v", err)
	}
	if _, err := s.FindByPrefix("aaa"); !errors.Is(err, ErrPrefixShort) {
		t.Fatalf("short prefix err = %v", err)
	}
	if b, err := s.FindByPrefix("aaaa2"); err != nil || b.ID[:5] != "aaaa2" {
		t.Fatalf("longer prefix: %v %v", b, err)
	}
}

func TestInvalidIDs(t *testing.T) {
	s := newStore(t)
	if _, err := s.Load("../etc"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if _, err := s.Lock("../etc"); err == nil {
		t.Fatalf("lock of invalid id should fail")
	}
}

func TestUpdateKeepsConcurrentChanges(t *testing.T) {
	s := newStore(t)
	b, err := s.Create(sample())
	if err != nil {
		t.Fatal(err)
	}
	const n = 20
	wantMounts, wantArgs := len(b.Mounts)+n/2, len(b.HarnessArgs)+n/2
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Update(b.ID, func(b *Box) {
				if i%2 == 0 {
					b.Mounts = append(b.Mounts, Mount{Host: "/m", Box: "/work/m", Mode: ModeRO})
				} else {
					b.HarnessArgs = append(b.HarnessArgs, "x")
				}
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	got, _ := s.Load(b.ID)
	if len(got.Mounts) != wantMounts || len(got.HarnessArgs) != wantArgs {
		t.Errorf("lost updates: %d mounts, %d args", len(got.Mounts), len(got.HarnessArgs))
	}
	if _, err := s.Update("nope", func(*Box) {}); err == nil {
		t.Error("updating a missing box succeeded")
	}
}

func TestDisplayTitle(t *testing.T) {
	if got := DisplayTitle("  a\nb  "); got != "a b" {
		t.Errorf("got %q", got)
	}
	long := strings.Repeat("é", 50)
	got := DisplayTitle(long)
	if n := utf8.RuneCountInString(got); n != MaxDisplayTitle || !strings.HasSuffix(got, "…") {
		t.Errorf("got %q (%d)", got, n)
	}
}
