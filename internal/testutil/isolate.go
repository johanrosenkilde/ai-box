package testutil

import (
	"path/filepath"
	"testing"
)

// Isolate points HOME and the AI_BOX_DATA, AI_BOX_CONFIG and AI_BOX_CACHE
// folders at new folders inside the test's temp folder, and returns the
// folder that holds them.
func Isolate(t testing.TB) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("AI_BOX_DATA", filepath.Join(root, "data"))
	t.Setenv("AI_BOX_CONFIG", filepath.Join(root, "config"))
	t.Setenv("AI_BOX_CACHE", filepath.Join(root, "cache"))
	return root
}
