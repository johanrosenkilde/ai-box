//go:build docker

package integration

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	_ "github.com/johanrosenkilde/ai-box/internal/harness/fake"
	"github.com/johanrosenkilde/ai-box/internal/image"
	"github.com/johanrosenkilde/ai-box/internal/launch"
	"github.com/johanrosenkilde/ai-box/internal/paths"
	"github.com/johanrosenkilde/ai-box/internal/status"
)

type fakeRig struct {
	l      *launch.Launcher
	p      paths.Paths
	proj   string
	stderr *bytes.Buffer
}

// newFakeRig makes a launcher that runs the fake harness on the Alpine base
// image, with private data, config and cache folders.
func newFakeRig(t *testing.T, profileToml string) *fakeRig {
	t.Helper()
	r := requireDocker(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := paths.Paths{Data: filepath.Join(root, "data"), Config: filepath.Join(root, "config"), Cache: filepath.Join(root, "cache")}
	proj := filepath.Join(root, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	alpine, err := filepath.Abs("testdata/alpine-base.Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	toml := fmt.Sprintf("base_dockerfile = %q\n[profiles.default]\nharness = \"fake\"\n%s", alpine, profileToml)
	cfg, err := config.Parse([]byte(toml), p.Config)
	if err != nil {
		t.Fatal(err)
	}
	stderr := &bytes.Buffer{}
	b := &image.Builder{Runner: r, Paths: p}
	t.Cleanup(func() {
		if os.Getenv("AI_BOX_KEEP_IMAGES") == "1" {
			return
		}
		st, _ := image.LoadState(p.ImagesFile())
		for _, tags := range st.Tags {
			for _, tag := range tags {
				r.RemoveImage(context.Background(), tag)
			}
		}
	})
	l := &launch.Launcher{
		Paths: p, Store: box.NewStore(p.BoxesDir()), Docker: r, Config: cfg, Images: b,
		Host:    harness.HostInfo{Home: root, UID: os.Getuid(), GID: os.Getgid()},
		HostEnv: map[string]string{},
		Cwd:     proj, Stdin: strings.NewReader(""), Stdout: stderr, Stderr: stderr,
	}
	return &fakeRig{l: l, p: p, proj: proj, stderr: stderr}
}

func (f *fakeRig) onlyBox(t *testing.T) *box.Box {
	t.Helper()
	all, err := f.l.Store.List()
	if err != nil || len(all) != 1 {
		t.Fatalf("boxes = %v err = %v", all, err)
	}
	return all[0]
}

func TestFakeHarnessNewExitResume(t *testing.T) {
	f := newFakeRig(t, "[profiles.default.env]\nFAKE_EXIT = \"4\"\n")
	ctx := context.Background()
	code, err := f.l.New(ctx, launch.NewRequest{})
	if err != nil || code != 4 {
		t.Fatalf("code=%d err=%v\n%s", code, err, f.stderr)
	}
	b := f.onlyBox(t)
	transcript := filepath.Join(f.l.Store.StateDir(b.ID), ".fake", b.SessionID+".jsonl")
	if _, err := os.Stat(transcript); err != nil {
		t.Fatalf("no transcript under state: %v\n%s", err, f.stderr)
	}
	if !strings.Contains(f.stderr.String(), "harness exited with code 4") {
		t.Errorf("stderr:\n%s", f.stderr)
	}
	code, err = f.l.Resume(ctx, launch.ResumeRequest{Box: b.ID})
	if err != nil || code != 4 {
		t.Fatalf("resume code=%d err=%v\n%s", code, err, f.stderr)
	}
	inv, err := os.ReadFile(filepath.Join(f.l.Store.StateDir(b.ID), ".fake", "invocations"))
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("new %s\nresume %s\n", b.SessionID, b.SessionID)
	if string(inv) != want {
		t.Errorf("invocations = %q, want %q", inv, want)
	}
	// The container user has the host's UID: files in the state are ours.
	info, err := os.Stat(transcript)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() == 0 {
		t.Error("empty transcript")
	}
}

func TestStatusFileFollowsTheHarnessAndEndsStopped(t *testing.T) {
	f := newFakeRig(t, "[profiles.default.env]\nFAKE_BUSY = \"4\"\n")
	seen := map[string]bool{}
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for {
			select {
			case <-done:
				return
			case <-time.After(100 * time.Millisecond):
			}
			all, _ := f.l.Store.List()
			if len(all) != 1 {
				continue
			}
			if st, ok, _ := status.Read(f.l.Store.StatusDir(all[0].ID)); ok {
				seen[st.State] = true
			}
		}
	}()
	code, err := f.l.New(context.Background(), launch.NewRequest{})
	close(done)
	<-finished
	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v\n%s", code, err, f.stderr)
	}
	if !seen[status.Busy] || !seen[status.Idle] {
		t.Errorf("states seen while running: %v", seen)
	}
	b := f.onlyBox(t)
	st, _, _ := status.Read(f.l.Store.StatusDir(b.ID))
	if st.State != status.Stopped {
		t.Errorf("final status = %+v", st)
	}
}
