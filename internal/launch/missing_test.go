package launch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johanrosenkilde/ai-box/internal/box"
)

type scripted struct {
	choices []Choice
	folders []string
	asked   []bool // canDrop of each question
}

func (s *scripted) Choose(host, boxPath string, canDrop bool) (Choice, error) {
	s.asked = append(s.asked, canDrop)
	c := s.choices[0]
	s.choices = s.choices[1:]
	return c, nil
}

func (s *scripted) Folder() (string, error) {
	f := s.folders[0]
	s.folders = s.folders[1:]
	return f, nil
}

func missingBox(t *testing.T) (*box.Box, string) {
	dir := t.TempDir()
	return &box.Box{
		Primary: box.Mount{Host: filepath.Join(dir, "main"), Box: "/work/main", Mode: box.ModeRW},
		Mounts: []box.Mount{
			{Host: filepath.Join(dir, "lib"), Box: "/work/lib", Mode: box.ModeRO},
			{Host: filepath.Join(dir, "here"), Box: "/work/here", Mode: box.ModeRO},
		},
	}, dir
}

func mk(t *testing.T, dir string, names ...string) {
	for _, n := range names {
		if err := os.MkdirAll(filepath.Join(dir, n), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNothingMissing(t *testing.T) {
	b, dir := missingBox(t)
	mk(t, dir, "main", "lib", "here")
	changed, err := ResolveMissingMounts(b, nil, "", dir)
	if changed || err != nil {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
}

func TestDropMissingMount(t *testing.T) {
	b, dir := missingBox(t)
	mk(t, dir, "main", "here")
	p := &scripted{choices: []Choice{ChoiceDrop}}
	changed, err := ResolveMissingMounts(b, p, "", dir)
	if !changed || err != nil {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if len(b.Mounts) != 1 || b.Mounts[0].Box != "/work/here" {
		t.Errorf("mounts = %+v", b.Mounts)
	}
}

func TestReplaceMountKeepsBoxPathAndRetriesMissingAnswer(t *testing.T) {
	b, dir := missingBox(t)
	mk(t, dir, "main", "here", "newlib")
	p := &scripted{choices: []Choice{ChoiceReplace}, folders: []string{"nope", "newlib"}}
	changed, err := ResolveMissingMounts(b, p, "", dir)
	if !changed || err != nil {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	m := b.Mounts[0]
	if m.Host != filepath.Join(dir, "newlib") || m.Box != "/work/lib" || m.Mode != box.ModeRO {
		t.Errorf("mount = %+v", m)
	}
}

func TestPrimaryCannotBeDropped(t *testing.T) {
	b, dir := missingBox(t)
	mk(t, dir, "lib", "here", "moved")
	p := &scripted{choices: []Choice{ChoiceReplace}, folders: []string{filepath.Join(dir, "moved")}}
	if _, err := ResolveMissingMounts(b, p, "", dir); err != nil {
		t.Fatal(err)
	}
	if p.asked[0] {
		t.Error("drop was offered for the primary folder")
	}
	if b.Primary.Host != filepath.Join(dir, "moved") || b.Primary.Box != "/work/main" {
		t.Errorf("primary = %+v", b.Primary)
	}
}

func TestAbort(t *testing.T) {
	b, dir := missingBox(t)
	mk(t, dir, "main", "here")
	_, err := ResolveMissingMounts(b, &scripted{choices: []Choice{ChoiceAbort}}, "", dir)
	if !errors.Is(err, ErrAbortedByUser) {
		t.Fatalf("err = %v", err)
	}
}

func TestBlankBoxPrimaryIsNotChecked(t *testing.T) {
	b, dir := missingBox(t)
	b.Blank = true
	mk(t, dir, "lib", "here")
	if changed, err := ResolveMissingMounts(b, nil, "", dir); changed || err != nil {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
}

func TestResumeWithoutTerminalFailsOnMissingMount(t *testing.T) {
	r := newRig(t, "")
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	b := r.onlyBox(t)
	if err := os.RemoveAll(r.proj); err != nil {
		t.Fatal(err)
	}
	_, err := r.l.Resume(context.Background(), ResumeRequest{Box: b.ID})
	if err == nil || !strings.Contains(err.Error(), "no longer exists") {
		t.Fatalf("err = %v", err)
	}
}

func TestResumeSavesTheAnswers(t *testing.T) {
	r := newRig(t, "")
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	b := r.onlyBox(t)
	moved := filepath.Join(filepath.Dir(r.proj), "moved")
	if err := os.Rename(r.proj, moved); err != nil {
		t.Fatal(err)
	}
	r.l.Prompter = &scripted{choices: []Choice{ChoiceReplace}, folders: []string{moved}}
	if _, err := r.l.Resume(context.Background(), ResumeRequest{Box: b.ID}); err != nil {
		t.Fatal(err)
	}
	if got := r.onlyBox(t).Primary.Host; got != moved {
		t.Errorf("primary host = %s", got)
	}
}
