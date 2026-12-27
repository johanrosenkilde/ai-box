package cli

import (
	"bytes"
	"testing"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/status"
	"github.com/johanrosenkilde/ai-box/internal/testutil"
)

var lsNow = time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

// lsStore makes a running box with a fresh heartbeat, a running box with a
// stale one, a stopped box and a running stealth box.
func lsStore(t *testing.T) (*box.Store, string) {
	t.Helper()
	root := t.TempDir()
	store := box.NewStore(root)
	mk := func(id, title string, ago time.Duration) {
		_, err := store.Create(box.Box{
			ID: id, Harness: "claude", Profile: "default", Title: title,
			CreatedAt: lsNow.Add(-ago), LastActiveAt: lsNow.Add(-ago),
			Primary:   box.Mount{Host: "/Users/test/code/x", Box: "/work/x", Mode: "rw"},
			SessionID: "657f6892-69c9-4753-9e27-9260f079dab1",
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	mk("11111111-1111-4111-8111-111111111111", "busy one", time.Minute)
	mk("22222222-2222-4222-8222-222222222222", "stale one", time.Hour)
	mk("33333333-3333-4333-8333-333333333333", "stopped one", 3*24*time.Hour)
	st := func(id, state string, checked time.Duration) {
		err := status.Write(store.StatusDir(id), status.Status{
			State: state, Since: lsNow.Add(-time.Minute), Checked: lsNow.Add(-checked), Session: "657f6892-69c9-4753-9e27-9260f079dab1",
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	st("11111111-1111-4111-8111-111111111111", status.Busy, 3*time.Second)
	st("22222222-2222-4222-8222-222222222222", status.Busy, time.Minute)
	st("33333333-3333-4333-8333-333333333333", status.Idle, time.Hour)
	if err := store.CreateStealthEntry("44444444-4444-4444-8444-444444444444", "claude"); err != nil {
		t.Fatal(err)
	}
	// A stopped stealth entry is never listed.
	if err := store.CreateStealthEntry("55555555-5555-4555-8555-555555555555", "claude"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222", "44444444-4444-4444-8444-444444444444"} {
		l, err := store.Lock(id)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Release() })
	}
	return store, root
}

func TestLsGolden(t *testing.T) {
	store, root := lsStore(t)
	// Fixed creation time for the stealth entry.
	rows, err := ListRows(store, lsNow)
	if err != nil {
		t.Fatal(err)
	}
	for i := range rows {
		if rows[i].Stealth {
			rows[i].CreatedAt, rows[i].LastActiveAt = lsNow.Add(-time.Minute), lsNow.Add(-time.Minute)
		}
	}
	var text, js bytes.Buffer
	writeLs(&text, rows, false, lsNow)
	writeLs(&js, rows, true, lsNow)
	ph := map[string]string{root: "$DATA"}
	testutil.Golden(t, "ls/text.txt", text.String(), ph)
	testutil.Golden(t, "ls/json.txt", js.String(), ph)
}
