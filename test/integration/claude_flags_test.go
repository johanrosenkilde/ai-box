//go:build docker

// Package integration holds tests that need a running Docker daemon. They run
// with AI_BOX_DOCKER_TESTS=1 go test -tags docker ./test/integration/...
package integration

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/docker"
)

func requireDocker(t *testing.T) *docker.Exec {
	t.Helper()
	if os.Getenv("AI_BOX_DOCKER_TESTS") != "1" {
		t.Skip("set AI_BOX_DOCKER_TESTS=1 to run Docker tests")
	}
	return docker.NewExec()
}

// TestClaudeCodeHasSessionFlags checks that the Claude Code CLI has the flags
// that the claude adapter's Command relies on.
func TestClaudeCodeHasSessionFlags(t *testing.T) {
	r := requireDocker(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	var out bytes.Buffer
	code, err := r.Run(ctx, docker.RunSpec{Args: []string{
		"run", "--rm", "node:lts-bookworm-slim", "sh", "-c",
		"npm install -g @anthropic-ai/claude-code >/dev/null 2>&1 && claude --help",
	}}, docker.IO{Out: &out, Err: &out})
	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v\n%s", code, err, out.String())
	}
	for _, flag := range []string{"--session-id", "--resume", "--dangerously-skip-permissions", "--settings"} {
		if !strings.Contains(out.String(), flag) {
			t.Errorf("claude --help does not mention %s", flag)
		}
	}
}
