package testutil_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/johanrosenkilde/ai-box/internal/testutil"
)

var secretRE = regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]*`)

// TestTestdataHasNoSecrets walks testdata/ and rejects API keys and the
// real home folder.
func TestTestdataHasNoSecrets(t *testing.T) {
	root := filepath.Join(testutil.RepoRoot(t), "testdata")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range secretRE.FindAllString(string(data), -1) {
			if m != "sk-ant-REDACTED" {
				t.Errorf("%s contains %q", path, m)
			}
		}
		if strings.Contains(string(data), "/Users/johan") {
			t.Errorf("%s contains /Users/johan", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
