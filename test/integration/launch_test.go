//go:build docker

package integration

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/github"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	fakeadapter "github.com/johanrosenkilde/ai-box/internal/harness/fake"
	"github.com/johanrosenkilde/ai-box/internal/image"
	"github.com/johanrosenkilde/ai-box/internal/launch"
	"github.com/johanrosenkilde/ai-box/internal/paths"
	"github.com/johanrosenkilde/ai-box/internal/status"
	"github.com/johanrosenkilde/ai-box/internal/testguard"
	"github.com/johanrosenkilde/ai-box/internal/tmux"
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

func TestGitCredentialHelperIsForGitHubOnly(t *testing.T) {
	r := requireDocker(t)
	alpine, _ := filepath.Abs("testdata/alpine-base.Dockerfile")
	res := ensureImage(t, r, &fakeadapter.Adapter{}, alpine)
	dir := t.TempDir()
	dir, _ = filepath.EvalSymlinks(dir)
	if err := github.WriteFiles(dir, github.Token{Value: "ghp_integration"}); err != nil {
		t.Fatal(err)
	}
	run := func(script string) (string, int) {
		var out bytes.Buffer
		code, err := r.Run(context.Background(), docker.RunSpec{Args: []string{
			"run", "--rm", "-e", "AI_BOX_UID=1234", "-e", "AI_BOX_GID=5678",
			"-e", "GIT_CONFIG_GLOBAL=" + github.GitConfigPath,
			"--mount", "type=bind,source=" + dir + ",target=" + github.BoxDir + ",readonly",
			res.Tag, "sh", "-c", script,
		}}, docker.IO{Out: &out, Err: &out})
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out.String()), code
	}
	if out, _ := run("git config --get-urlmatch credential.helper https://example.com"); out != "" {
		t.Errorf("helper for example.com: %q", out)
	}
	if out, code := run("git config --get-urlmatch credential.helper https://github.com"); out == "" || code != 0 {
		t.Errorf("no helper for github.com: %q (%d)", out, code)
	}
	out, _ := run("printf 'protocol=https\\nhost=github.com\\n\\n' | git credential fill")
	if !strings.Contains(out, "password=ghp_integration") {
		t.Errorf("credential fill: %q", out)
	}
}

// dockerOut runs docker and returns its trimmed output.
func dockerOut(args ...string) string {
	out, _ := dockerCmd(args...).Output()
	return strings.TrimSpace(string(out))
}

// dockerCmd is the only way for these tests to call the docker binary
// directly. It panics unless the daemon is the test daemon.
func dockerCmd(args ...string) *exec.Cmd {
	if err := testguard.CheckDocker("docker"); err != nil {
		panic(err)
	}
	return exec.Command("docker", args...)
}

// TestTmuxRestartWithNewMounts runs a box in a detached tmux session, adds a
// mount the way the F1 menu does, and checks that a second container starts
// with the mount and resumes the same session.
func TestTmuxRestartWithNewMounts(t *testing.T) {
	tmuxBin, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux is not installed")
	}
	f := newFakeRig(t, "[profiles.default.env]\nFAKE_SLEEP = \"120\"\n")
	r := docker.NewExec()
	f.l.NewFrontend = func(id string) launch.Frontend {
		return tmux.New(tmux.Options{
			Tmux: tmuxBin, Docker: r.Path(), Self: "/usr/bin/true", BoxID: id,
			Dir: filepath.Join(f.p.RunDir(id), "tmux"), Cwd: f.proj, Env: append(os.Environ(), "TMUX_TMPDIR="+socketDir(t)),
		})
	}
	f.l.TTY = true
	extra, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	type result struct {
		code int
		err  error
	}
	done := make(chan result, 1)
	go func() {
		code, err := f.l.New(context.Background(), launch.NewRequest{})
		done <- result{code, err}
	}()
	var id string
	waitFor := func(what string, cond func() bool) {
		t.Helper()
		for range 240 {
			if cond() {
				return
			}
			select {
			case res := <-done:
				t.Fatalf("launcher ended while waiting for %s: %+v\n%s", what, res, f.stderr)
			case <-time.After(250 * time.Millisecond):
			}
		}
		t.Fatalf("timeout waiting for %s\n%s", what, f.stderr)
	}
	containerID := func() string {
		return dockerOut("inspect", "--format", "{{.Id}}", launch.ContainerName(id))
	}
	waitFor("the first container", func() bool {
		all, _ := f.l.Store.List()
		if len(all) == 1 {
			id = all[0].ID
		}
		return id != "" && containerID() != "" && dockerOut("inspect", "--format", "{{.State.Running}}", launch.ContainerName(id)) == "true"
	})
	first := containerID()
	if strings.Contains(dockerOut("inspect", "--format", "{{json .Mounts}}", launch.ContainerName(id)), extra) {
		t.Fatal("the extra mount is there before it was added")
	}

	if _, err := f.l.Store.Update(id, func(b *box.Box) {
		b.Mounts = append(b.Mounts, box.Mount{Host: extra, Box: "/work/extra", Mode: box.ModeRW})
	}); err != nil {
		t.Fatal(err)
	}
	if err := launch.RequestRestart(context.Background(), r, f.p, id); err != nil {
		t.Fatal(err)
	}
	waitFor("the second container", func() bool {
		c := containerID()
		return c != "" && c != first && dockerOut("inspect", "--format", "{{.State.Running}}", launch.ContainerName(id)) == "true"
	})
	mounts := dockerOut("inspect", "--format", "{{json .Mounts}}", launch.ContainerName(id))
	if !strings.Contains(mounts, extra) {
		t.Errorf("mounts of the second container: %s", mounts)
	}
	b := f.onlyBox(t)
	inv, err := os.ReadFile(filepath.Join(f.l.Store.StateDir(id), ".fake", "invocations"))
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("new %s\nresume %s\n", b.SessionID, b.SessionID); string(inv) != want {
		t.Errorf("invocations = %q, want %q", inv, want)
	}

	// Stopping without a request ends the box.
	if err := r.Stop(context.Background(), launch.ContainerName(id)); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-done:
		if res.err != nil || res.code == 0 {
			t.Errorf("result after stop: %+v\n%s", res, f.stderr)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("the launcher did not end after the stop")
	}
	if dockerOut("ps", "-a", "-q", "--filter", "label=ai-box.box="+id) != "" {
		t.Error("a container of the box is left")
	}
	if !strings.Contains(f.stderr.String(), "restarting") {
		t.Errorf("stderr:\n%s", f.stderr)
	}
}

// socketDir makes a folder for tmux sockets inside the temp folder, short
// enough for the socket path limit.
func socketDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "x")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}
