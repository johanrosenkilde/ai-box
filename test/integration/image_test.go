//go:build docker

package integration

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/harness/claude"
	"github.com/johanrosenkilde/ai-box/internal/image"
	"github.com/johanrosenkilde/ai-box/internal/paths"
)

// ensureImage builds the images with a private data and cache folder. Images
// are removed at the end of the test unless AI_BOX_KEEP_IMAGES=1, which makes
// repeated runs quick.
func ensureImage(t *testing.T, r *docker.Exec, adapter harness.Adapter, baseDockerfile string) image.Result {
	t.Helper()
	root := t.TempDir()
	b := &image.Builder{
		Runner: r,
		Paths:  paths.Paths{Data: filepath.Join(root, "data"), Cache: filepath.Join(root, "cache")},
	}
	if testing.Verbose() {
		b.Out = os.Stderr
	}
	cfg, err := config.Parse(nil, root)
	if err != nil {
		t.Fatal(err)
	}
	prof, err := cfg.Resolve("default")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	res, err := b.Ensure(ctx, image.Request{Adapter: adapter, Profile: prof, BaseDockerfile: baseDockerfile})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	again, err := b.Ensure(ctx, image.Request{Adapter: adapter, Profile: prof, BaseDockerfile: baseDockerfile})
	elapsed := time.Since(start)
	if err != nil || again.Tag != res.Tag || len(again.Built) != 0 {
		t.Fatalf("second ensure: %+v err=%v", again, err)
	}
	t.Logf("unchanged launch: image check took %v", elapsed)
	if elapsed > 2*time.Second {
		t.Errorf("image check took %v", elapsed)
	}
	if os.Getenv("AI_BOX_KEEP_IMAGES") != "1" {
		t.Cleanup(func() {
			st, _ := image.LoadState(b.Paths.ImagesFile())
			for _, tags := range st.Tags {
				for _, tag := range tags {
					r.RemoveImage(context.Background(), tag)
				}
			}
		})
	}
	return res
}

func runIn(t *testing.T, r *docker.Exec, tag string, uid, gid int, cmd ...string) string {
	t.Helper()
	var out bytes.Buffer
	args := []string{"run", "--rm",
		"-e", fmt.Sprintf("AI_BOX_UID=%d", uid), "-e", fmt.Sprintf("AI_BOX_GID=%d", gid),
		tag}
	code, err := r.Run(context.Background(), docker.RunSpec{Args: append(args, cmd...)}, docker.IO{Out: &out, Err: &out})
	if err != nil || code != 0 {
		t.Fatalf("%v: code=%d err=%v\n%s", cmd, code, err, out.String())
	}
	return strings.TrimSpace(out.String())
}

func TestClaudeImageOnDefaultBase(t *testing.T) {
	r := requireDocker(t)
	res := ensureImage(t, r, &claude.Adapter{}, "")
	for _, uid := range [][2]int{{501, 20}, {1234, 5678}} {
		got := runIn(t, r, res.Tag, uid[0], uid[1], "sh", "-c", "echo $(id -u):$(id -g) $HOME; claude --version")
		if !strings.HasPrefix(got, fmt.Sprintf("%d:%d /home/user", uid[0], uid[1])) {
			t.Errorf("uid %v: %q", uid, got)
		}
	}
	for _, tool := range []string{"python3", "uv", "node", "tsc", "rg", "gh", "git", "ai-box-status"} {
		runIn(t, r, res.Tag, 501, 20, "sh", "-c", "command -v "+tool)
	}
	runIn(t, r, res.Tag, 501, 20, "sudo", "-n", "true")
}

func TestClaudeImageOnAlpineBase(t *testing.T) {
	r := requireDocker(t)
	df, err := filepath.Abs("testdata/alpine-base.Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	res := ensureImage(t, r, &claude.Adapter{}, df)
	got := runIn(t, r, res.Tag, 1234, 5678, "sh", "-c", "echo $(id -u):$(id -g); claude --version")
	if !strings.HasPrefix(got, "1234:5678") {
		t.Errorf("got %q", got)
	}
	runIn(t, r, res.Tag, 1234, 5678, "sudo", "-n", "true")
}

// TestClaudeSettingsFlagAddsHooks checks that hooks from --settings run in
// addition to the hooks of the user's settings.json. The run has no
// credentials, so Claude Code stops at the login error after its SessionStart
// hooks have run.
func TestClaudeSettingsFlagAddsHooks(t *testing.T) {
	r := requireDocker(t)
	res := ensureImage(t, r, &claude.Adapter{}, "")
	hook := func(file string) string {
		return `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"touch ` + file + `"}]}]}}`
	}
	script := "mkdir -p ~/.claude && cat > ~/.claude/settings.json <<'EOF'\n" + hook("/tmp/hook-user") + "\nEOF\n" +
		"cat > /tmp/extra.json <<'EOF'\n" + hook("/tmp/hook-extra") + "\nEOF\n" +
		"timeout 120 claude -p hi --settings /tmp/extra.json >/dev/null 2>&1; ls /tmp/hook-* 2>&1"
	got := runIn(t, r, res.Tag, 501, 20, "bash", "-c", script)
	if !strings.Contains(got, "/tmp/hook-user") || !strings.Contains(got, "/tmp/hook-extra") {
		t.Fatalf("hooks that ran: %q", got)
	}
}
