package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rogpeppe/go-internal/testscript"

	"github.com/johanrosenkilde/ai-box/internal/fakedocker"
	_ "github.com/johanrosenkilde/ai-box/internal/harness/fake"
)

func TestMain(m *testing.M) {
	os.Exit(testscript.RunMain(m, map[string]func() int{
		"ai-box":     func() int { return Execute(os.Args[1:], os.Stdin, os.Stdout, os.Stderr) },
		"fakedocker": func() int { return fakedocker.Main(os.Args[1:]) },
	}))
}

// TestScript runs the scripts in testdata/script against the real command
// line with a fake docker binary. The environment of a script has its own
// data, config and cache folders, a home folder with a work folder, and
// FAKEDOCKER_LOG for the recorded docker calls.
func TestScript(t *testing.T) {
	testscript.Run(t, testscript.Params{
		Dir: "testdata/script",
		Setup: func(env *testscript.Env) error {
			w := env.WorkDir
			for _, d := range []string{"data", "config", "cache", "home", "proj"} {
				if err := os.MkdirAll(filepath.Join(w, d), 0o755); err != nil {
					return err
				}
			}
			env.Setenv("TMPDIR", w) // the test guard allows folders inside the temp folder
			env.Setenv("HOME", filepath.Join(w, "home"))
			env.Setenv("AI_BOX_DATA", filepath.Join(w, "data"))
			env.Setenv("AI_BOX_CONFIG", filepath.Join(w, "config"))
			env.Setenv("AI_BOX_CACHE", filepath.Join(w, "cache"))
			env.Setenv("AI_BOX_DOCKER", "fakedocker")
			env.Setenv("FAKEDOCKER_LOG", filepath.Join(w, "docker.log"))
			env.Setenv("FAKEDOCKER_IMAGES", "all")
			env.Setenv("TERM", "dumb")
			return nil
		},
	})
}
