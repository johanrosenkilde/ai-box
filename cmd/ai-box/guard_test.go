package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestBinaryWithAIBoxTestRefusesTheRealFolders runs the built program, which
// isn't a test binary, and checks that AI_BOX_TEST=1 turns the guard on.
func TestBinaryWithAIBoxTestRefusesTheRealFolders(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "ai-box")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	run := func(env ...string) (string, error) {
		cmd := exec.Command(bin, "ls")
		cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "TMPDIR=" + root}, env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	// The default folders are under a home folder outside the temp folder.
	out, err := run("HOME=/home/someone", "AI_BOX_TEST=1")
	if err == nil || !strings.Contains(out, "test guard") {
		t.Errorf("with AI_BOX_TEST=1: err = %v, output %q", err, out)
	}
	for _, v := range []string{"AI_BOX_DATA", "AI_BOX_CONFIG", "AI_BOX_CACHE"} {
		env := []string{"HOME=" + filepath.Join(root, "home"), "AI_BOX_TEST=1",
			"AI_BOX_DATA=" + filepath.Join(root, "d"), "AI_BOX_CONFIG=" + filepath.Join(root, "c"), "AI_BOX_CACHE=" + filepath.Join(root, "k")}
		for i, kv := range env {
			if strings.HasPrefix(kv, v+"=") {
				env[i] = v + "=/var/tmp/real"
			}
		}
		if out, err := run(env...); err == nil || !strings.Contains(out, "test guard") {
			t.Errorf("%s outside the temp folder: err = %v, output %q", v, err, out)
		}
	}
	// Without AI_BOX_TEST the program is the plain one and uses what it is given.
	if out, err := run("HOME="+filepath.Join(root, "home"), "AI_BOX_DATA="+filepath.Join(root, "d"),
		"AI_BOX_CONFIG="+filepath.Join(root, "c"), "AI_BOX_CACHE=/var/tmp/real-not-used"); err != nil {
		t.Errorf("plain run: %v\n%s", err, out)
	}
	if out, err := run("HOME="+filepath.Join(root, "home"), "AI_BOX_TEST=1", "AI_BOX_DATA="+filepath.Join(root, "d"),
		"AI_BOX_CONFIG="+filepath.Join(root, "c"), "AI_BOX_CACHE="+filepath.Join(root, "k")); err != nil {
		t.Errorf("guarded run inside the temp folder: %v\n%s", err, out)
	}
}
