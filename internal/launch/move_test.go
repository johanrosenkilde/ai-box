package launch

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johanrosenkilde/ai-box/internal/box"
)

// movedRig has a stopped box in r.proj and a sibling folder to move it to.
func movedRig(t *testing.T, newName string) (*rig, *box.Box, string) {
	t.Helper()
	r := newRig(t, "")
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(filepath.Dir(r.proj), newName)
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	return r, r.onlyBox(t), dst
}

func relocations(r *rig, b *box.Box) string {
	data, _ := os.ReadFile(filepath.Join(r.l.Store.StateDir(b.ID), ".fake", "relocations"))
	return string(data)
}

func TestMoveToAFolderWithTheSameNameChangesOnlyTheHostPath(t *testing.T) {
	r, b, _ := movedRig(t, "proj")
	// The same name in another parent folder.
	dst := filepath.Join(t.TempDir(), "proj")
	os.MkdirAll(dst, 0o755)
	res, err := r.l.Move(context.Background(), MoveRequest{Box: b.ID, Path: dst})
	if err != nil {
		t.Fatal(err)
	}
	got := r.onlyBox(t)
	if got.Primary.Host != dst || got.Primary.Box != "/work/proj" || got.Primary.Mode != box.ModeRW {
		t.Errorf("primary = %+v", got.Primary)
	}
	if relocations(r, b) != "" {
		t.Errorf("Relocate was called: %q", relocations(r, b))
	}
	if res.OldHost != r.proj || len(got.Mounts) != 0 {
		t.Errorf("res = %+v mounts = %v", res, got.Mounts)
	}
}

func TestMoveToAFolderWithAnotherNameRelocatesTheSession(t *testing.T) {
	r, b, dst := movedRig(t, "renamed")
	if _, err := r.l.Move(context.Background(), MoveRequest{Box: b.ID[:8], Path: dst}); err != nil {
		t.Fatal(err)
	}
	got := r.onlyBox(t)
	if got.Primary.Host != dst || got.Primary.Box != "/work/renamed" {
		t.Errorf("primary = %+v", got.Primary)
	}
	if relocations(r, b) != "/work/proj /work/renamed\n" {
		t.Errorf("relocations = %q", relocations(r, b))
	}
	if got.SessionID != b.SessionID || got.ID != b.ID || got.Title != b.Title {
		t.Errorf("other properties changed: %+v", got)
	}
}

func TestMoveKeepOldAddsTheOldFolderReadWrite(t *testing.T) {
	r, b, dst := movedRig(t, "renamed")
	if _, err := r.l.Move(context.Background(), MoveRequest{Box: b.ID, Path: dst, KeepOld: true}); err != nil {
		t.Fatal(err)
	}
	got := r.onlyBox(t)
	if len(got.Mounts) != 1 || got.Mounts[0] != (box.Mount{Host: r.proj, Box: "/work/proj", Mode: box.ModeRW}) {
		t.Errorf("mounts = %+v", got.Mounts)
	}
}

func TestMoveKeepOldWithTheSameNameGivesTheOldFolderAnotherBoxPath(t *testing.T) {
	r, b, _ := movedRig(t, "x")
	dst := filepath.Join(t.TempDir(), "proj")
	os.MkdirAll(dst, 0o755)
	if _, err := r.l.Move(context.Background(), MoveRequest{Box: b.ID, Path: dst, KeepOld: true}); err != nil {
		t.Fatal(err)
	}
	got := r.onlyBox(t)
	if got.Primary.Box != "/work/proj" || len(got.Mounts) != 1 || got.Mounts[0].Box == "/work/proj" || got.Mounts[0].Host != r.proj {
		t.Errorf("primary = %+v mounts = %+v", got.Primary, got.Mounts)
	}
}

func TestMoveDetectsTheRepoAgain(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	r, b, dst := movedRig(t, "clone")
	r.l.Git = nil // the real git
	gitIn(t, dst, "init", "-q")
	gitIn(t, dst, "remote", "add", "origin", "git@github.com:o/n.git")
	if _, err := r.l.Move(context.Background(), MoveRequest{Box: b.ID, Path: dst}); err != nil {
		t.Fatal(err)
	}
	got := r.onlyBox(t)
	if got.Repo == nil || *got.Repo != (box.Repo{ID: "github.com/o/n", Source: box.RepoRemote}) {
		t.Errorf("repo = %v", got.Repo)
	}
}

func TestMoveRefusals(t *testing.T) {
	r, b, dst := movedRig(t, "renamed")
	ctx := context.Background()

	if _, err := r.l.Move(ctx, MoveRequest{Box: b.ID, Path: filepath.Join(dst, "missing")}); err == nil || !strings.Contains(err.Error(), "not a folder") {
		t.Errorf("missing folder: %v", err)
	}
	if _, err := r.l.Move(ctx, MoveRequest{Box: b.ID, Path: r.proj}); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("same folder: %v", err)
	}
	lock, err := r.l.Store.Lock(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.l.Move(ctx, MoveRequest{Box: b.ID, Path: dst})
	lock.Release()
	if err == nil || !strings.Contains(err.Error(), "running") {
		t.Errorf("running box: %v", err)
	}
	if got := r.onlyBox(t); got.Primary.Host != r.proj {
		t.Errorf("a refused move changed the box: %+v", got.Primary)
	}

	if _, err := r.l.New(ctx, NewRequest{Blank: true}); err != nil {
		t.Fatal(err)
	}
	all, _ := r.l.Store.List()
	for _, c := range all {
		if c.Blank {
			if _, err := r.l.Move(ctx, MoveRequest{Box: c.ID, Path: dst}); err == nil || !strings.Contains(err.Error(), "blank") {
				t.Errorf("blank box: %v", err)
			}
		}
	}
}

func TestMoveRelativePathIsRelativeToTheCurrentFolder(t *testing.T) {
	r, b, dst := movedRig(t, "sibling")
	r.l.Cwd = r.proj
	if _, err := r.l.Move(context.Background(), MoveRequest{Box: b.ID, Path: "../sibling"}); err != nil {
		t.Fatal(err)
	}
	if got := r.onlyBox(t); got.Primary.Host != dst {
		t.Errorf("primary = %+v", got.Primary)
	}
}

func TestMoveFailureOfRelocateLeavesTheBoxAlone(t *testing.T) {
	r, b, dst := movedRig(t, "renamed")
	// A folder where the fake wants to write its record makes Relocate fail.
	os.MkdirAll(filepath.Join(r.l.Store.StateDir(b.ID), ".fake", "relocations"), 0o755)
	if _, err := r.l.Move(context.Background(), MoveRequest{Box: b.ID, Path: dst}); err == nil {
		t.Fatal("expected an error")
	}
	if got := r.onlyBox(t); got.Primary.Host != r.proj || got.Primary.Box != "/work/proj" {
		t.Errorf("primary = %+v", got.Primary)
	}
}
