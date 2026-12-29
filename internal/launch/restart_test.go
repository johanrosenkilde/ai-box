package launch

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/docker"
)

// menuChange imitates what the F1 menu does: it changes box.json and asks for
// a restart.
func menuChange(t *testing.T, r *rig, change func(*box.Box)) {
	t.Helper()
	b := r.onlyBox(t)
	if _, err := r.l.Store.Update(b.ID, change); err != nil {
		t.Fatal(err)
	}
	if err := RequestRestart(context.Background(), r.fake, r.p, b.ID); err != nil {
		t.Fatal(err)
	}
}

func TestRestartRequestRunsAgainWithNewMountsAndResumes(t *testing.T) {
	r := newRig(t, "")
	extra := t.TempDir()
	runs := 0
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		runs++
		b := r.onlyBox(t)
		if runs == 1 {
			dir := filepath.Join(r.l.Store.StateDir(b.ID), ".fake")
			os.WriteFile(filepath.Join(dir, b.SessionID+".jsonl"), []byte(`{"role":"user","text":"hi"}`+"\n"), 0o644)
			menuChange(t, r, func(b *box.Box) {
				b.Mounts = append(b.Mounts, box.Mount{Host: extra, Box: "/work/extra", Mode: box.ModeRW})
			})
			return 143, nil
		}
		return 0, nil
	}
	code, err := r.l.New(context.Background(), NewRequest{})
	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v\n%s", code, err, r.stderr)
	}
	calls := r.fake.CallsTo("Run")
	if len(calls) != 2 {
		t.Fatalf("runs = %d", len(calls))
	}
	b := r.onlyBox(t)
	first, second := strings.Join(calls[0].Args, " "), strings.Join(calls[1].Args, " ")
	if strings.Contains(first, "/work/extra") || !strings.Contains(first, "--session-id "+b.SessionID) {
		t.Errorf("first run = %s", first)
	}
	if !strings.Contains(second, "source="+extra+",target=/work/extra") || !strings.Contains(second, "fake-harness --resume "+b.SessionID) {
		t.Errorf("second run = %s", second)
	}
	if len(r.fake.CallsTo("Stop")) != 1 || len(r.fake.CallsTo("Remove")) < 2 {
		t.Errorf("stop/remove calls: %v", r.fake.Calls)
	}
	if strings.Count(r.stderr.String(), "harness exited") != 1 {
		t.Errorf("the exit report should appear once:\n%s", r.stderr)
	}
	if len(b.Mounts) != 1 || b.Mounts[0].Box != "/work/extra" {
		t.Errorf("mounts after exit = %+v", b.Mounts)
	}
}

func TestRestartRepoIsDetectedAgain(t *testing.T) {
	r := newRig(t, "")
	r.l.Git = func(ctx context.Context, dir string, args ...string) (string, error) {
		return "", os.ErrNotExist
	}
	runs := 0
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		runs++
		if runs == 1 {
			// A remote appears while the box runs.
			r.l.Git = func(ctx context.Context, dir string, args ...string) (string, error) {
				switch {
				case len(args) > 0 && args[0] == "rev-parse":
					return r.proj, nil
				case len(args) > 0 && args[0] == "remote":
					return "origin", nil
				case len(args) > 0 && args[0] == "config":
					return "git@github.com:o/n.git", nil
				}
				return "git@github.com:o/n.git", nil
			}
			menuChange(t, r, func(*box.Box) {})
			return 143, nil
		}
		if b := r.onlyBox(t); b.Repo == nil || b.Repo.Source != box.RepoRemote {
			t.Errorf("repo at the second run = %+v", b.Repo)
		}
		return 0, nil
	}
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	if runs != 2 {
		t.Fatalf("runs = %d", runs)
	}
}

func TestProfileChangeOfTheMenuApplies(t *testing.T) {
	r := newRig(t, "[profiles.default]\nharness = \"fake\"\n[profiles.other]\nextends = \"default\"\n[profiles.other.env]\nMARK = \"second\"\n")
	runs := 0
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		runs++
		if runs == 1 {
			menuChange(t, r, func(b *box.Box) { b.Profile = "other" })
			return 143, nil
		}
		return 0, nil
	}
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	calls := r.fake.CallsTo("Run")
	if len(calls) != 2 || strings.Contains(strings.Join(calls[0].Args, " "), "MARK") || !strings.Contains(strings.Join(calls[1].Args, " "), "MARK") {
		t.Fatalf("calls = %v", calls)
	}
}

func TestRequestRestartNeedsARunningBox(t *testing.T) {
	r := newRig(t, "")
	if err := RequestRestart(context.Background(), r.fake, r.p, "6f1c2b0e-3d4a-4c1e-9a77-0b5e8f2d9c11"); err == nil {
		t.Fatal("no error for a box without a run folder")
	}
}
