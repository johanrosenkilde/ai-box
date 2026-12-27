// Package testutil has helpers shared by tests.
package testutil

import (
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite golden files")

// RepoRoot returns the folder that holds go.mod.
func RepoRoot(t testing.TB) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..")
}

// GoldenPath is the path of a golden file under testdata/golden.
func GoldenPath(t testing.TB, name string) string {
	return filepath.Join(RepoRoot(t), "testdata", "golden", name)
}

// Golden compares got with the golden file, or rewrites the file with
// -update. Placeholders map a literal string, such as a temp folder, to the
// text that replaces it before comparing.
func Golden(t testing.TB, name, got string, placeholders map[string]string) {
	t.Helper()
	for from, to := range placeholders {
		if from != "" {
			got = strings.ReplaceAll(got, from, to)
		}
	}
	path := GoldenPath(t, name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("missing golden file %s (run with -update): %v", path, err)
	}
	if string(want) != got {
		t.Errorf("output differs from %s (run with -update to rewrite):\n--- got ---\n%s\n--- want ---\n%s", path, got, want)
	}
}
