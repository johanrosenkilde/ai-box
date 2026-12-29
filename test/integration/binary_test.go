//go:build docker

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/image"
)

// buildBinary builds cmd/ai-box, with extra go build flags.
func buildBinary(t *testing.T, flags ...string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "ai-box")
	args := append([]string{"build", "-o", out}, flags...)
	args = append(args, "github.com/johanrosenkilde/ai-box/cmd/ai-box")
	if b, err := exec.Command("go", args...).CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, b)
	}
	return out
}

// binaryEnv is a private environment for the built binary.
type binaryEnv struct {
	bin, root, proj string
	env             []string
}

func newBinaryEnv(t *testing.T, bin, configToml string) *binaryEnv {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &binaryEnv{bin: bin, root: root, proj: filepath.Join(root, "proj")}
	for _, d := range []string{"data", "config", "cache", "home", "proj"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "config", "config.toml"), []byte(configToml), 0o600); err != nil {
		t.Fatal(err)
	}
	dockerBin, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	e.env = []string{
		"HOME=" + filepath.Join(root, "home"),
		"PATH=/usr/bin:/bin:" + filepath.Dir(dockerBin),
		"AI_BOX_DATA=" + filepath.Join(root, "data"),
		"AI_BOX_CONFIG=" + filepath.Join(root, "config"),
		"AI_BOX_CACHE=" + filepath.Join(root, "cache"),
		"AI_BOX_DOCKER=" + dockerBin,
		"TERM=dumb",
		// The binary has the same guard as the test process: it uses only
		// the test daemon and folders inside the temp folder.
		"AI_BOX_TEST=1",
		"TMPDIR=" + os.TempDir(),
		"DOCKER_HOST=" + os.Getenv("DOCKER_HOST"),
		"AI_BOX_TEST_DOCKER_HOST=" + os.Getenv("AI_BOX_TEST_DOCKER_HOST"),
		"DOCKER_TLS_VERIFY=" + os.Getenv("DOCKER_TLS_VERIFY"),
		"DOCKER_CERT_PATH=" + os.Getenv("DOCKER_CERT_PATH"),
	}
	return e
}

// run runs the binary in the project folder and returns its output and exit
// code.
func (e *binaryEnv) run(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, e.bin, args...)
	cmd.Dir = e.proj
	cmd.Env = e.env
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return out.String(), errb.String(), code
}

// TestBinaryRegistersTheClaudeAdapter runs the plain binary, as users get it.
func TestBinaryRegistersTheClaudeAdapter(t *testing.T) {
	bin := buildBinary(t)
	e := newBinaryEnv(t, bin, "")
	out, errs, code := e.run(t, "internal", "harnesses")
	if code != 0 {
		t.Fatalf("code %d: %s", code, errs)
	}
	got := strings.Fields(out)
	if len(got) != 1 || got[0] != "claude" {
		t.Errorf("registered harnesses = %v, want [claude]", got)
	}
}

// TestBinaryNewAndResume runs `ai-box new` and `ai-box resume` of a binary
// built with the fake harness against real Docker.
func TestBinaryNewAndResume(t *testing.T) {
	r := requireDocker(t)
	alpine, err := filepath.Abs("testdata/alpine-base.Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	bin := buildBinary(t, "-tags", "aiboxfake")
	toml := fmt.Sprintf(`base_dockerfile = %q
[profiles.default]
harness = "fake"
[profiles.default.env]
FAKE_EXIT = "3"
GITHUB_TOKEN = "integration-dummy"
`, alpine)
	e := newBinaryEnv(t, bin, toml)
	t.Cleanup(func() {
		if os.Getenv("AI_BOX_KEEP_IMAGES") == "1" {
			return
		}
		st, _ := image.LoadState(filepath.Join(e.root, "data", "images.json"))
		for _, tags := range st.Tags {
			for _, tag := range tags {
				r.RemoveImage(context.Background(), tag)
			}
		}
	})

	out, errs, code := e.run(t, "internal", "harnesses")
	if code != 0 || !strings.Contains(out, "claude") || !strings.Contains(out, "fake") {
		t.Fatalf("harnesses: code %d, %q, %s", code, out, errs)
	}

	_, errs, code = e.run(t, "new", "--plain", "--title", "binary test")
	if code != 3 || !strings.Contains(errs, "harness exited with code 3") {
		t.Fatalf("new: code %d\n%s", code, errs)
	}
	out, errs, code = e.run(t, "ls", "--json")
	if code != 0 {
		t.Fatalf("ls: %d %s", code, errs)
	}
	var row struct {
		box.Box
		Running bool   `json:"running"`
		State   string `json:"state"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &row); err != nil {
		t.Fatalf("ls output %q: %v", out, err)
	}
	if row.Running || row.State != "stopped" || row.Title != "binary test" {
		t.Errorf("ls row = %+v", row)
	}

	_, errs, code = e.run(t, "resume", "--plain", row.ID[:8])
	if code != 3 {
		t.Fatalf("resume: code %d\n%s", code, errs)
	}
	inv, err := os.ReadFile(filepath.Join(e.root, "data", "boxes", row.ID, "state", ".fake", "invocations"))
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("new %s\nresume %s\n", row.SessionID, row.SessionID); string(inv) != want {
		t.Errorf("invocations = %q, want %q", inv, want)
	}

	left, err := r.List(context.Background(), map[string]string{"ai-box.box": row.ID})
	if err != nil || len(left) != 0 {
		t.Errorf("containers left for the box: %v err=%v", left, err)
	}
}
