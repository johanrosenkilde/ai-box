package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johanrosenkilde/ai-box/internal/testutil"
)

const profilesConfig = `
default_profile = "default"

[profiles.default]
harness = "claude"
forward_env = ["ANTHROPIC_BASE_URL"]

[profiles.default.env]
ANTHROPIC_API_KEY = { command = "echo SECRET123" }

[profiles.default.mounts]
"~/.npmrc" = { file = "~/.npmrc", optional = true }

[profiles.default.prompt]
text = "Prefer small commits."

[profiles.imaging]
extends = "default"
custom_dockerfile = "~/.config/ai-box/Dockerfile.imaging"

[profiles.docker]
extends = "default"
privileged = true
docker_run_args = ["--device", "/dev/fuse"]

[profiles.pi]
extends = "default"
harness = "pi"

[profiles.broken]
extends = "default"
bogus = 1

[profiles.lost]
extends = "missing"
`

func TestProfilesGolden(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "config.toml"), []byte(profilesConfig), 0o600)
	testutil.Isolate(t)
	t.Setenv("AI_BOX_CONFIG", dir)
	var out, errb bytes.Buffer
	if code := Execute([]string{"profiles"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if strings.Contains(out.String(), "SECRET123") {
		t.Fatalf("output contains a value")
	}
	testutil.Golden(t, "profiles.txt", out.String(), map[string]string{dir: "$CONFIG"})
}

func TestProfilesWithoutConfig(t *testing.T) {
	testutil.Isolate(t)
	var out, errb bytes.Buffer
	if code := Execute([]string{"profiles"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if got := out.String(); got != "default (default)  harness=claude\n" {
		t.Fatalf("got %q", got)
	}
}
