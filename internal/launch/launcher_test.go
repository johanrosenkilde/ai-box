package launch

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	_ "github.com/johanrosenkilde/ai-box/internal/harness/fake"
	"github.com/johanrosenkilde/ai-box/internal/image"
	"github.com/johanrosenkilde/ai-box/internal/paths"
)

type rig struct {
	l      *Launcher
	fake   *docker.Fake
	stderr *bytes.Buffer
	proj   string
	p      paths.Paths
}

func newRig(t *testing.T, configToml string) *rig {
	t.Helper()
	root := t.TempDir()
	p := paths.Paths{Data: filepath.Join(root, "data"), Config: filepath.Join(root, "config"), Cache: filepath.Join(root, "cache")}
	proj := filepath.Join(root, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	if configToml == "" {
		configToml = "[profiles.default]\nharness = \"fake\"\n"
	}
	cfg, err := config.Parse([]byte(configToml), p.Config)
	if err != nil {
		t.Fatal(err)
	}
	fake := &docker.Fake{Images: map[string]bool{}}
	stderr := &bytes.Buffer{}
	l := &Launcher{
		Paths: p, Store: box.NewStore(p.BoxesDir()), Docker: fake, Config: cfg,
		Images:  &image.Builder{Runner: fake, Paths: p},
		Host:    harness.HostInfo{Home: filepath.Join(root, "home"), UID: 501, GID: 20},
		HostEnv: map[string]string{"TERM": "xterm", "SECRET_HOST_VAR": "nope"},
		Cwd:     proj, Stdin: strings.NewReader(""), Stdout: &bytes.Buffer{}, Stderr: stderr,
	}
	return &rig{l: l, fake: fake, stderr: stderr, proj: proj, p: p}
}

func (r *rig) onlyBox(t *testing.T) *box.Box {
	t.Helper()
	all, err := r.l.Store.List()
	if err != nil || len(all) != 1 {
		t.Fatalf("boxes = %v, err = %v", all, err)
	}
	return all[0]
}

func TestNewBoxRunsAndRemovesTheContainer(t *testing.T) {
	r := newRig(t, "")
	code, err := r.l.New(context.Background(), NewRequest{Title: "t"})
	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	b := r.onlyBox(t)
	if b.Primary.Host != r.proj || b.Primary.Box != "/work/proj" || b.Title != "t" || b.TitleSource != box.TitleFromUser {
		t.Fatalf("box = %+v", b)
	}
	runs := r.fake.CallsTo("Run")
	if len(runs) != 1 {
		t.Fatalf("runs = %v", runs)
	}
	cmd := strings.Join(runs[0].Args, " ")
	if !strings.Contains(cmd, "fake-harness --session-id "+b.SessionID) {
		t.Errorf("run = %s", cmd)
	}
	if len(r.fake.CallsTo("Remove")) == 0 {
		t.Error("container was not removed")
	}
	if r.l.Store.IsRunning(b.ID) {
		t.Error("lock is still held")
	}
	if !strings.Contains(r.stderr.String(), "harness exited normally (code 0)") {
		t.Errorf("stderr = %s", r.stderr)
	}
}

func TestExitCodeIsPassedThrough(t *testing.T) {
	r := newRig(t, "")
	r.fake.RunExit = 7
	code, err := r.l.New(context.Background(), NewRequest{})
	if err != nil || code != 7 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	if !strings.Contains(r.stderr.String(), "harness exited with code 7") {
		t.Errorf("stderr = %s", r.stderr)
	}
}

func TestResumeOfRunningBoxFails(t *testing.T) {
	r := newRig(t, "")
	var inner error
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		b := r.onlyBox(t)
		_, inner = r.l.Resume(ctx, ResumeRequest{Box: b.ID})
		return 0, nil
	}
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	if inner == nil || !strings.Contains(inner.Error(), "already running") {
		t.Fatalf("inner = %v", inner)
	}
}

func TestResumeUsesTheSession(t *testing.T) {
	r := newRig(t, "")
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		b := r.onlyBox(t)
		dir := filepath.Join(r.l.Store.StateDir(b.ID), ".fake")
		os.WriteFile(filepath.Join(dir, b.SessionID+".jsonl"), []byte(`{"role":"user","text":"first words"}`+"\n"), 0o644)
		return 0, nil
	}
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	b := r.onlyBox(t)
	if b.Title != "first words" {
		t.Errorf("title = %q", b.Title)
	}
	r.fake.RunFunc = nil
	if _, err := r.l.Resume(context.Background(), ResumeRequest{Box: b.ID[:6]}); err != nil {
		t.Fatal(err)
	}
	runs := r.fake.CallsTo("Run")
	last := strings.Join(runs[len(runs)-1].Args, " ")
	if !strings.Contains(last, "fake-harness --resume "+b.SessionID) {
		t.Errorf("resume run = %s", last)
	}
}

func TestLeftoverContainersAreRemoved(t *testing.T) {
	r := newRig(t, "")
	r.fake.Containers = map[string]docker.Container{
		"old": {ID: "old", Name: "ai-box-old", Labels: map[string]string{LabelBox: "11111111-1111-4111-8111-111111111111"}},
	}
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range r.fake.CallsTo("Remove") {
		if c.Args[0] == "old" {
			found = true
		}
	}
	if !found {
		t.Errorf("calls = %v", r.fake.Calls)
	}
}

func TestFailedLaunchLeavesNoBox(t *testing.T) {
	r := newRig(t, "")
	r.fake.Errors = map[string]error{"Build": errors.New("no network")}
	if _, err := r.l.New(context.Background(), NewRequest{}); err == nil {
		t.Fatal("expected an error")
	}
	all, _ := r.l.Store.List()
	if len(all) != 0 {
		t.Fatalf("boxes left: %v", all)
	}
}

func TestBlankBoxHasItsOwnFolder(t *testing.T) {
	r := newRig(t, "")
	if _, err := r.l.New(context.Background(), NewRequest{Blank: true}); err != nil {
		t.Fatal(err)
	}
	b := r.onlyBox(t)
	if b.Primary.Host != r.l.Store.WorkDir(b.ID) || b.Primary.Box != "/work/blank" {
		t.Fatalf("primary = %+v", b.Primary)
	}
	if !strings.Contains(r.stderr.String(), b.Primary.Host) {
		t.Errorf("work folder not reported: %s", r.stderr)
	}
}

func TestResumeProfileMustKeepTheHarness(t *testing.T) {
	r := newRig(t, "[profiles.default]\nharness = \"fake\"\n[profiles.other]\nharness = \"claude\"\n")
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	b := r.onlyBox(t)
	_, err := r.l.Resume(context.Background(), ResumeRequest{Box: b.ID, Profile: "other"})
	if err == nil || !strings.Contains(err.Error(), "harness") {
		t.Fatalf("err = %v", err)
	}
}
