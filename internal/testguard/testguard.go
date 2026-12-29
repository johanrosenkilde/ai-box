// Package testguard keeps development and test runs away from the user's real
// boxes. The guard is active inside a test binary and whenever AI_BOX_TEST=1
// is set. While it is active, the code that reaches the host refuses anything
// outside the temp folder (os.TempDir) and any Docker daemon other than the
// test daemon that scripts/test-docker.sh starts.
package testguard

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Environment variables of the guard.
const (
	// EnvTest turns the guard on for programs that aren't test binaries.
	EnvTest = "AI_BOX_TEST"
	// EnvTestDockerHost is set by scripts/test-docker.sh to the address of
	// the test daemon. It must equal DOCKER_HOST.
	EnvTestDockerHost = "AI_BOX_TEST_DOCKER_HOST"
	// DaemonLabel is the label that the test daemon is started with. The
	// daemon of a real Docker installation doesn't have it.
	DaemonLabel = "ai-box-test-daemon=1"
)

// Active reports whether the guard is on.
func Active() bool {
	return testing.Testing() || os.Getenv(EnvTest) == "1"
}

// resolve makes path absolute and follows symlinks as far as the path exists,
// so that /var and /private/var on macOS compare equal.
func resolve(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	rest := ""
	for p := abs; ; p = filepath.Dir(p) {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(r, rest), nil
		}
		if filepath.Dir(p) == p {
			return abs, nil
		}
		rest = filepath.Join(filepath.Base(p), rest)
	}
}

// InTempDir reports whether path is inside os.TempDir, after resolving
// symlinks. The temp folder itself doesn't count as inside.
func InTempDir(path string) bool {
	tmp, err := resolve(os.TempDir())
	if err != nil {
		return false
	}
	p, err := resolve(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(tmp, p)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// CheckPath returns an error when the guard is active and path is outside
// the temp folder. what describes the folder, for the message.
func CheckPath(what, path string) error {
	if !Active() || InTempDir(path) {
		return nil
	}
	return fmt.Errorf("refusing %s %q: the test guard is active and only folders inside %s are allowed", what, path, os.TempDir())
}

// UserHomeDir is os.UserHomeDir, except that an active guard refuses a home
// folder outside the temp folder.
func UserHomeDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if err := CheckPath("home folder", home); err != nil {
		return "", err
	}
	return home, nil
}
