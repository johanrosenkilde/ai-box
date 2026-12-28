package cli

import (
	"bytes"
	"context"
	"strings"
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
	repos := map[string]*box.Repo{
		"11111111-1111-4111-8111-111111111111": {ID: "github.com/o/x", Source: box.RepoRemote},
		"22222222-2222-4222-8222-222222222222": {ID: "github.com/o/x", Source: box.RepoRemote},
		"33333333-3333-4333-8333-333333333333": {ID: "x", Source: box.RepoFolder},
	}
	mk := func(id, title string, ago time.Duration) {
		_, err := store.Create(box.Box{
			ID: id, Harness: "claude", Profile: "default", Title: title,
			CreatedAt: lsNow.Add(-ago), LastActiveAt: lsNow.Add(-ago),
			Primary:   box.Mount{Host: "/Users/test/code/x", Box: "/work/x", Mode: "rw"},
			SessionID: "657f6892-69c9-4753-9e27-9260f079dab1", Repo: repos[id],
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

func TestShowGolden(t *testing.T) {
	store, root := lsStore(t)
	rows, err := ListRows(store, lsNow)
	if err != nil {
		t.Fatal(err)
	}
	var text, js bytes.Buffer
	writeShow(&text, rows[0], false)
	writeShow(&js, rows[0], true)
	ph := map[string]string{root: "$DATA"}
	testutil.Golden(t, "show/text.txt", text.String(), ph)
	testutil.Golden(t, "show/json.txt", js.String(), ph)
}

func TestFilters(t *testing.T) {
	store, _ := lsStore(t)
	rows, _ := ListRows(store, lsNow)
	ids := func(f boxFilter) string {
		var out []string
		for _, r := range filterRows(rows, f, true) {
			out = append(out, r.ID[:1])
		}
		return strings.Join(out, "")
	}
	for _, tc := range []struct {
		name string
		f    boxFilter
		want string
	}{
		{"no filter shows everything, stealth included", boxFilter{}, "1234"},
		{"repo by full ID", boxFilter{repo: "github.com/o/x"}, "12"},
		{"repo by short form", boxFilter{repo: "o/x"}, "12"},
		{"repo by folder-source ID", boxFilter{repo: "x"}, "3"},
		{"unknown repo", boxFilter{repo: "nope"}, ""},
		{"folder", boxFilter{folder: "/Users/test/code/x"}, "123"},
		{"other folder", boxFilter{folder: "/Users/test/code/y"}, ""},
		{"both", boxFilter{repo: "o/x", folder: "/Users/test/code/x"}, "12"},
	} {
		if got := ids(tc.f); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestResolveFilterDots(t *testing.T) {
	ff := filterFlags{repo: "o/x", folder: "sub/../dir"}
	f, _ := ff.resolve(context.Background(), "/w/proj")
	if f.repo != "o/x" || f.folder != "/w/proj/dir" {
		t.Errorf("%+v", f)
	}
	ff = filterFlags{folder: "."}
	if f, _ := ff.resolve(context.Background(), "/w/proj"); f.folder != "/w/proj" {
		t.Errorf("%+v", f)
	}
	ff = filterFlags{repo: "."}
	if f, _ := ff.resolve(context.Background(), t.TempDir()); f.repo == "" || f.repo == "." {
		t.Errorf("%+v", f)
	}
}
