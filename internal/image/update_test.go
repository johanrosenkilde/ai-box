package image

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/harness/claude"
)

// versioned is a Claude adapter whose newest version is set by the test.
type versioned struct {
	claude.Adapter
	latest string
	err    error
}

func (v *versioned) LatestVersion(context.Context) (string, error) { return v.latest, v.err }

var epoch = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func seed(t *testing.T, b *Builder, version string, checked time.Time) {
	t.Helper()
	err := UpdateState(b.Paths.ImagesFile(), func(s *State) {
		s.Harnesses["claude"] = HarnessRecord{Version: version, Checked: checked}
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestUpdateDue(t *testing.T) {
	week := 168 * time.Hour
	rec := func(checked, attempted time.Time) *State {
		return &State{Harnesses: map[string]HarnessRecord{"claude": {Version: "1", Checked: checked, Attempted: attempted}}}
	}
	cases := []struct {
		name string
		st   *State
		now  time.Time
		want bool
	}{
		{"no record is a foreground build", &State{Harnesses: map[string]HarnessRecord{}}, epoch, false},
		{"before the interval", rec(epoch, time.Time{}), epoch.Add(week - time.Hour), false},
		{"after the interval", rec(epoch, time.Time{}), epoch.Add(week + time.Hour), true},
		{"recent failed attempt", rec(epoch, epoch.Add(week)), epoch.Add(week + time.Hour), false},
		{"old failed attempt", rec(epoch, epoch.Add(week)), epoch.Add(week + RetryAfter), true},
	}
	for _, tc := range cases {
		if got := tc.st.UpdateDue("claude", tc.now, week); got != tc.want {
			t.Errorf("%s: due = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestUpdateBuildsANewVersionAndRecordsIt(t *testing.T) {
	b, fake := newBuilder(t)
	seed(t, b, "1.0.0", epoch)
	up := &Updater{Builder: b, Now: func() time.Time { return epoch.Add(200 * time.Hour) }}
	out, err := up.Update(context.Background(), &versioned{latest: "1.1.0"}, "", nil)
	if err != nil || out.Version != "1.1.0" || !out.Built {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	st, _ := LoadState(b.Paths.ImagesFile())
	if rec := st.Harnesses["claude"]; rec.Version != "1.1.0" || !rec.Checked.Equal(epoch.Add(200*time.Hour)) {
		t.Errorf("record = %+v", rec)
	}
	built := false
	for _, c := range fake.CallsTo("Build") {
		if len(c.Args[0]) > 0 && c.Args[0][:len("ai-box-claude:1.1.0-")] == "ai-box-claude:1.1.0-" {
			built = true
		}
	}
	if !built {
		t.Errorf("no build of the new harness layer: %v", fake.Calls)
	}
}

func TestUpdateWithTheSameVersionOnlyRefreshesTheCheck(t *testing.T) {
	b, fake := newBuilder(t)
	seed(t, b, "1.0.0", epoch)
	up := &Updater{Builder: b, Now: func() time.Time { return epoch.Add(time.Hour) }}
	out, err := up.Update(context.Background(), &versioned{latest: "1.0.0"}, "", nil)
	if err != nil || out.Built || len(fake.CallsTo("Build")) != 0 {
		t.Fatalf("out=%+v err=%v builds=%d", out, err, len(fake.CallsTo("Build")))
	}
	st, _ := LoadState(b.Paths.ImagesFile())
	if !st.Harnesses["claude"].Checked.Equal(epoch.Add(time.Hour)) {
		t.Errorf("record = %+v", st.Harnesses["claude"])
	}
}

func TestFailedUpdateKeepsTheRecordedVersionAndTags(t *testing.T) {
	cases := map[string]func(*Builder, *docker.Fake) *versioned{
		"build fails": func(b *Builder, f *docker.Fake) *versioned {
			f.Errors = map[string]error{"Build": errors.New("broken")}
			return &versioned{latest: "2.0.0"}
		},
		"offline": func(b *Builder, f *docker.Fake) *versioned {
			return &versioned{err: errors.New("no network")}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			b, fake := newBuilder(t)
			seed(t, b, "1.0.0", epoch)
			before, _ := LoadState(b.Paths.ImagesFile())
			up := &Updater{Builder: b, Now: func() time.Time { return epoch.Add(time.Hour) }}
			if _, err := up.Update(context.Background(), setup(b, fake), "", nil); err == nil {
				t.Fatal("expected an error")
			}
			after, _ := LoadState(b.Paths.ImagesFile())
			rec := after.Harnesses["claude"]
			if rec.Version != "1.0.0" || !rec.Checked.Equal(epoch) || !rec.Attempted.Equal(epoch.Add(time.Hour)) {
				t.Errorf("record = %+v", rec)
			}
			if len(after.Tags) != len(before.Tags) {
				t.Errorf("tags changed: %v", after.Tags)
			}
		})
	}
}

func TestFirstUseBuildsInTheForeground(t *testing.T) {
	b, fake := newBuilder(t)
	req := request(t)
	req.Version = ""
	req.Adapter = &versioned{latest: "3.0.0"}
	res, err := b.Ensure(context.Background(), req)
	if err != nil || len(res.Built) == 0 || len(fake.CallsTo("Build")) == 0 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	st, _ := LoadState(b.Paths.ImagesFile())
	if st.Harnesses["claude"].Version != "3.0.0" {
		t.Errorf("record = %+v", st.Harnesses["claude"])
	}
}

func TestTryLockExcludesASecondHolder(t *testing.T) {
	path := t.TempDir() + "/update.lock"
	release, ok, err := TryLock(path)
	if err != nil || !ok {
		t.Fatalf("first: ok=%v err=%v", ok, err)
	}
	if _, ok, _ := TryLock(path); ok {
		t.Error("second holder got the lock")
	}
	release()
	if release, ok, _ := TryLock(path); !ok {
		t.Error("lock not free after release")
	} else {
		release()
	}
}
