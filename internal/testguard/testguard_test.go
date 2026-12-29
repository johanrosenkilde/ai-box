package testguard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestActiveInATestBinary(t *testing.T) {
	if !Active() {
		t.Fatal("the guard is off in a test binary")
	}
}

func TestInTempDir(t *testing.T) {
	tmp := t.TempDir()
	outside := "/usr/share/ai-box-no-such-folder"
	link := filepath.Join(tmp, "link")
	if err := os.Symlink("/usr", link); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{
		filepath.Join(tmp, "a", "b"):           true, // missing folders count by their existing parent
		tmp:                                    true,
		os.TempDir():                           false, // the temp folder itself isn't inside it
		outside:                                false,
		"/":                                    false,
		filepath.Join(os.TempDir(), "..", "x"): false,
		filepath.Join(link, "share"):           false, // a symlink out of the temp folder
	} {
		if got := InTempDir(path); got != want {
			t.Errorf("InTempDir(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestInTempDirIgnoresTheSymlinkOfTheTempFolder(t *testing.T) {
	real := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", alias)
	if !InTempDir(filepath.Join(real, "x")) {
		t.Error("a path under the real folder isn't inside the temp folder given as a symlink")
	}
}

func TestUserHomeDirRefusesARealHome(t *testing.T) {
	t.Setenv("HOME", "/home/someone")
	if _, err := UserHomeDir(); err == nil || !strings.Contains(err.Error(), "test guard") {
		t.Fatalf("error = %v, want a refusal", err)
	}
	home := filepath.Join(t.TempDir(), "home")
	t.Setenv("HOME", home)
	if got, err := UserHomeDir(); err != nil || got != home {
		t.Fatalf("UserHomeDir = %q, %v", got, err)
	}
}
