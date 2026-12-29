package launch

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	fakeadapter "github.com/johanrosenkilde/ai-box/internal/harness/fake"
	"github.com/johanrosenkilde/ai-box/internal/image"
)

// flaky is the fake harness under another name, with a newest version that
// the test controls.
type flaky struct {
	fakeadapter.Adapter
	mu     sync.Mutex
	latest string
	err    error
}

func (f *flaky) Name() string { return "flaky" }
func (f *flaky) LatestVersion(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.latest, f.err
}

var flakyAdapter = &flaky{latest: "1"}

func init() {
	harness.Register(flakyAdapter)
	config.Harnesses = append(config.Harnesses, "flaky")
}

var t0 = time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)

func updateRig(t *testing.T, now time.Time, checked time.Time) (*rig, *[]string) {
	t.Helper()
	r := newRig(t, "update_interval = \"24h\"\n[profiles.default]\nharness = \"flaky\"\n")
	var started []string
	r.l.StartUpdate = func(h string) error { started = append(started, h); return nil }
	r.l.Clock = func() time.Time { return now }
	err := image.UpdateState(r.p.ImagesFile(), func(s *image.State) {
		s.Harnesses["flaky"] = image.HarnessRecord{Version: "1", Checked: checked}
	})
	if err != nil {
		t.Fatal(err)
	}
	flakyAdapter.mu.Lock()
	flakyAdapter.latest, flakyAdapter.err = "1", nil
	flakyAdapter.mu.Unlock()
	return r, &started
}

func TestNoUpdateStartsBeforeTheInterval(t *testing.T) {
	r, started := updateRig(t, t0, t0.Add(-23*time.Hour))
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	if len(*started) != 0 {
		t.Errorf("started %v", *started)
	}
}

func TestBackgroundUpdateStartsAfterTheIntervalAndDoesntBlockTheLaunch(t *testing.T) {
	r, started := updateRig(t, t0, t0.Add(-25*time.Hour))
	// The background check can't be waited for: the launch must not ask
	// the adapter for the version itself.
	flakyAdapter.mu.Lock()
	flakyAdapter.err = errors.New("the launch must not look up versions")
	flakyAdapter.mu.Unlock()
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	if len(*started) != 1 || (*started)[0] != "flaky" {
		t.Errorf("started %v", *started)
	}
	if len(r.fake.CallsTo("Run")) != 1 {
		t.Errorf("the launch did not run")
	}
}

func TestForcedUpdateBuildsBeforeTheLaunch(t *testing.T) {
	r, started := updateRig(t, t0, t0)
	flakyAdapter.mu.Lock()
	flakyAdapter.latest = "2"
	flakyAdapter.mu.Unlock()
	if _, err := r.l.New(context.Background(), NewRequest{Update: true}); err != nil {
		t.Fatal(err)
	}
	if len(*started) != 0 {
		t.Errorf("a background update started as well: %v", *started)
	}
	run := r.fake.CallsTo("Run")[0].Args
	if !strings.Contains(strings.Join(run, " "), "ai-box-flaky:2-") {
		t.Errorf("run does not use version 2: %v", run)
	}
	if !strings.Contains(r.stderr.String(), "updated flaky from 1 to 2") {
		t.Errorf("stderr: %s", r.stderr)
	}
}

func TestOfflineForcedUpdateWarnsOnceAndUsesTheRecordedVersion(t *testing.T) {
	r, _ := updateRig(t, t0, t0)
	flakyAdapter.mu.Lock()
	flakyAdapter.err = errors.New("no network")
	flakyAdapter.mu.Unlock()
	if _, err := r.l.New(context.Background(), NewRequest{Update: true}); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(r.stderr.String(), "warn: couldn't update flaky"); n != 1 {
		t.Errorf("%d warnings:\n%s", n, r.stderr)
	}
	if !strings.Contains(strings.Join(r.fake.CallsTo("Run")[0].Args, " "), "ai-box-flaky:1-") {
		t.Errorf("run does not use the recorded version")
	}
}

func TestResumeStartsABackgroundUpdateToo(t *testing.T) {
	r, started := updateRig(t, t0, t0)
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	r.l.Clock = func() time.Time { return t0.Add(48 * time.Hour) }
	b := r.onlyBox(t)
	if _, err := r.l.Resume(context.Background(), ResumeRequest{Box: b.ID}); err != nil {
		t.Fatal(err)
	}
	if len(*started) != 1 {
		t.Errorf("started %v", *started)
	}
}
