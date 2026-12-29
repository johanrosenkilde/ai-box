package status

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/testutil"
)

func runHook(t *testing.T, dir, state string) {
	t.Helper()
	script := filepath.Join(testutil.RepoRoot(t), "assets", "docker", "ai-box-status")
	cmd := exec.Command("bash", script, state)
	cmd.Env = append(os.Environ(), "AI_BOX_STATUS_DIR="+dir, "AI_BOX_SESSION=sess-1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ai-box-status %s: %v\n%s", state, err, out)
	}
}

func TestHookScriptWritesTheSchemaAndKeepsSince(t *testing.T) {
	dir := t.TempDir()
	runHook(t, dir, "busy")
	first, ok, err := Read(dir)
	if err != nil || !ok {
		t.Fatalf("read: %v %v", ok, err)
	}
	if first.State != Busy || first.Session != "sess-1" || first.Since.IsZero() || first.Checked.IsZero() {
		t.Fatalf("status = %+v", first)
	}
	var raw map[string]any
	data, _ := os.ReadFile(filepath.Join(dir, FileName))
	if err := json.Unmarshal(data, &raw); err != nil || len(raw) != 4 {
		t.Fatalf("not the documented schema: %s (%v)", data, err)
	}

	// Same state again: since stays. Backdate it to see that.
	first.Since = first.Since.Add(-time.Hour)
	if err := Write(dir, first); err != nil {
		t.Fatal(err)
	}
	runHook(t, dir, "busy")
	same, _, _ := Read(dir)
	if !same.Since.Equal(first.Since) {
		t.Errorf("since changed without a state change: %v -> %v", first.Since, same.Since)
	}

	runHook(t, dir, "idle")
	idle, _, _ := Read(dir)
	if idle.State != Idle || idle.Since.Equal(first.Since) {
		t.Errorf("after idle: %+v", idle)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("leftover temporary files: %v", entries)
	}
}

func TestHookScriptRejectsOtherStates(t *testing.T) {
	script := filepath.Join(testutil.RepoRoot(t), "assets", "docker", "ai-box-status")
	if err := exec.Command("bash", script, "sleeping").Run(); err == nil {
		t.Fatal("expected failure")
	}
}

type fakeSource struct{ st harness.Status }

func (f *fakeSource) Status(string) (harness.Status, error) { return f.st, nil }

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newPoller(t *testing.T) (*Poller, *fakeSource, *clock, *[]string) {
	t.Helper()
	c := &clock{t: time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)}
	src := &fakeSource{st: harness.Status{State: "unknown"}}
	var changes []string
	p := &Poller{Dir: t.TempDir(), Session: "s", Source: src, Now: c.now,
		OnChange: func(state string, _ time.Time) { changes = append(changes, state) }}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	return p, src, c, &changes
}

func TestPollCorrectsAMissedTransition(t *testing.T) {
	p, src, c, changes := newPoller(t)
	c.t = c.t.Add(10 * time.Second)
	if err := Write(p.Dir, Status{State: Busy, Since: c.t, Checked: c.t, Session: "s"}); err != nil {
		t.Fatal(err)
	}
	if err := p.Poll(); err != nil {
		t.Fatal(err)
	}
	if st, _, _ := Read(p.Dir); st.State != Busy {
		t.Fatalf("state = %s", st.State)
	}
	// The user pressed Esc: the harness says idle, and the Stop hook never ran.
	c.t = c.t.Add(10 * time.Second)
	src.st = harness.Status{State: "idle", Updated: c.t.Add(-2 * time.Second)}
	if err := p.Poll(); err != nil {
		t.Fatal(err)
	}
	st, _, _ := Read(p.Dir)
	if st.State != Idle || !st.Since.Equal(src.st.Updated) {
		t.Fatalf("status = %+v", st)
	}
	if got := *changes; len(got) != 2 || got[0] != Busy || got[1] != Idle {
		t.Fatalf("changes = %v", got)
	}
}

func TestStaleHarnessStatusDoesNotUndoAHook(t *testing.T) {
	p, src, c, _ := newPoller(t)
	src.st = harness.Status{State: "idle", Updated: c.t.Add(-time.Minute)}
	c.t = c.t.Add(5 * time.Second)
	Write(p.Dir, Status{State: Busy, Since: c.t, Checked: c.t, Session: "s"})
	p.Poll()
	if st, _, _ := Read(p.Dir); st.State != Busy {
		t.Fatalf("state = %s, an older harness status won", st.State)
	}
}

func TestCheckedAdvancesAndOnChangeFiresOnlyOnChange(t *testing.T) {
	p, _, c, changes := newPoller(t)
	var last time.Time
	for i := 0; i < 3; i++ {
		c.t = c.t.Add(5 * time.Second)
		if err := p.Poll(); err != nil {
			t.Fatal(err)
		}
		st, _, _ := Read(p.Dir)
		if !st.Checked.Equal(c.t) || !st.Checked.After(last) {
			t.Fatalf("checked = %v, want %v", st.Checked, c.t)
		}
		last = st.Checked
	}
	if len(*changes) != 0 {
		t.Fatalf("changes = %v", *changes)
	}
}

func TestStopWritesStopped(t *testing.T) {
	p, _, c, _ := newPoller(t)
	c.t = c.t.Add(time.Minute)
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	st, _, _ := Read(p.Dir)
	if st.State != Stopped || st.Session != "s" || !st.Since.Equal(c.t) {
		t.Fatalf("status = %+v", st)
	}
}

func TestEffective(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	fresh := Status{State: Busy, Checked: now.Add(-10 * time.Second)}
	stale := Status{State: Busy, Checked: now.Add(-31 * time.Second)}
	tests := []struct {
		name    string
		st      Status
		file    bool
		running bool
		want    string
	}{
		{"fresh", fresh, true, true, Busy},
		{"stale", stale, true, true, Stopped},
		{"lock free", fresh, true, false, Stopped},
		{"no file", Status{}, false, true, Unknown},
	}
	for _, tt := range tests {
		if got := Effective(tt.st, tt.file, tt.running, now); got != tt.want {
			t.Errorf("%s: %s, want %s", tt.name, got, tt.want)
		}
	}
}

const id1 = "11111111-1111-4111-8111-111111111111"
const id2 = "22222222-2222-4222-8222-222222222222"

func TestSweep(t *testing.T) {
	store := box.NewStore(t.TempDir())
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	for _, id := range []string{id1, id2} {
		if _, err := store.Create(box.Box{ID: id, Harness: "fake"}); err != nil {
			t.Fatal(err)
		}
		Write(store.StatusDir(id), Status{State: Busy, Since: now.Add(-time.Hour), Checked: now.Add(-time.Hour)})
	}
	held, err := store.Lock(id2)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	if err := Sweep(store, now); err != nil {
		t.Fatal(err)
	}
	if st, _, _ := Read(store.StatusDir(id1)); st.State != Stopped {
		t.Errorf("free box: %+v", st)
	}
	if st, _, _ := Read(store.StatusDir(id2)); st.State != Busy {
		t.Errorf("held box was rewritten: %+v", st)
	}
}

func TestStealthEntryIsMinimalAndSweptWhenOrphaned(t *testing.T) {
	store := box.NewStore(t.TempDir())
	if err := store.CreateStealthEntry(id1, "claude"); err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	data, err := os.ReadFile(filepath.Join(store.Dir(id1), "box.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"schema", "id", "created_at", "harness", "stealth"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("missing %s", k)
		}
		delete(raw, k)
	}
	if len(raw) != 0 {
		t.Errorf("extra fields in the stealth entry: %v", raw)
	}
	entries, _ := os.ReadDir(store.Dir(id1))
	for _, e := range entries {
		if e.Name() != "box.json" && e.Name() != "status" {
			t.Errorf("unexpected %s in the stealth folder", e.Name())
		}
	}

	// A live launcher keeps its entry; a dead one's entry is removed.
	lock, err := store.Lock(id1)
	if err != nil {
		t.Fatal(err)
	}
	Sweep(store, time.Now())
	if _, err := os.Stat(store.Dir(id1)); err != nil {
		t.Fatalf("entry of a running box was removed: %v", err)
	}
	lock.Release()
	Sweep(store, time.Now())
	if _, err := os.Stat(store.Dir(id1)); !os.IsNotExist(err) {
		t.Fatalf("orphaned entry remains: %v", err)
	}
}

func TestPollerActiveWhenTheStateChangedSinceStart(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	p := &Poller{Dir: dir, Now: func() time.Time { return now }}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	if p.Active() {
		t.Error("active right after start")
	}
	Write(dir, Status{State: Busy, Since: now.Add(time.Second), Checked: now})
	if !p.Active() {
		t.Error("not active while busy")
	}
	Write(dir, Status{State: Idle, Since: now.Add(2 * time.Second), Checked: now})
	if !p.Active() {
		t.Error("not active after the turn")
	}
}
