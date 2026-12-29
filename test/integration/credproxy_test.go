//go:build docker

package integration

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/launch"
)

const integrationKey = "REAL-KEY-integration-0123456789"

// TestContainerReachesTheCredentialProxyAndNeverSeesTheKey runs a box whose
// harness requests the proxy through host.docker.internal with the token. The
// upstream, on the host, must see the real key. The container's environment
// and `docker inspect` must not contain it.
func TestContainerReachesTheCredentialProxyAndNeverSeesTheKey(t *testing.T) {
	f := newFakeRig(t, "[profiles.default.env]\nFAKE_PROBE = \"1\"\nFAKE_SLEEP = \"120\"\n")
	got := make(chan string, 4)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.Header.Get("x-api-key")
		io.WriteString(w, "pong-from-upstream")
	}))
	defer up.Close()
	f.l.HostEnv["FAKE_API_KEY"] = integrationKey
	f.l.HostEnv["FAKE_UPSTREAM"] = up.URL
	// The proxy listens on loopback. On OrbStack a container of the nested
	// test daemon resolves host.docker.internal to the host, as one of the
	// user's own containers does.

	done := make(chan struct{})
	go func() {
		defer close(done)
		f.l.New(context.Background(), launch.NewRequest{})
	}()
	var id string
	waitUntil(t, "the probe result", func() bool {
		all, _ := f.l.Store.List()
		if len(all) != 1 {
			return false
		}
		id = all[0].ID
		data, err := os.ReadFile(filepath.Join(f.l.Store.StatusDir(id), "probe-result"))
		return err == nil && len(data) > 0
	})
	result, _ := os.ReadFile(filepath.Join(f.l.Store.StatusDir(id), "probe-result"))
	envDump, _ := os.ReadFile(filepath.Join(f.l.Store.StatusDir(id), "probe-env"))
	inspect := dockerOut("inspect", launch.ContainerName(id))

	if strings.TrimSpace(string(result)) != "pong-from-upstream" {
		t.Errorf("the container's request gave %q\n%s", result, f.stderr)
	}
	select {
	case k := <-got:
		if k != integrationKey {
			t.Errorf("the upstream saw the key %q", k)
		}
	default:
		t.Error("the upstream got no request")
	}
	for name, text := range map[string]string{"the container's env": string(envDump), "docker inspect": inspect, "the launch output": f.stderr.String()} {
		if strings.Contains(text, integrationKey) {
			t.Errorf("the key is in %s", name)
		}
	}
	if !strings.Contains(string(envDump), "FAKE_BASE_URL=http://host.docker.internal:") {
		t.Errorf("env dump lacks the base URL:\n%s", envDump)
	}

	docker.NewExec().Stop(context.Background(), launch.ContainerName(id))
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("the launcher did not end")
	}
}

// TestStealthTranscriptIsWrittenFromTheVolume runs a stealth box and writes
// its transcript on the host with the helper container.
func TestStealthTranscriptIsWrittenFromTheVolume(t *testing.T) {
	f := newFakeRig(t, "[profiles.default.env]\nFAKE_SLEEP = \"120\"\n")
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.l.New(context.Background(), launch.NewRequest{Stealth: true, Title: "stealthy"})
	}()
	var id string
	waitUntil(t, "the stealth conversation", func() bool {
		all, _ := f.l.Store.List()
		if len(all) != 1 {
			return false
		}
		id = all[0].ID
		_, err := os.Stat(filepath.Join(f.p.RunDir(id), launch.ImageFile))
		return err == nil && strings.HasPrefix(dockerOut("exec", launch.ContainerName(id), "cat", "/home/user/.fake/invocations"), "new ")
	})
	b, err := launch.StealthStore(f.p).Load(id)
	if err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	path, err := launch.StealthTranscript(context.Background(), docker.NewExec(), f.p, f.l.Host, b, dest)
	if err != nil {
		t.Fatalf("%v\n%s", err, f.stderr)
	}
	data, _ := os.ReadFile(path)
	if filepath.Dir(path) != dest || !strings.Contains(string(data), "hello from the fake harness") {
		t.Errorf("%s:\n%s", path, data)
	}
	if left, _ := filepath.Glob(filepath.Join(f.p.RunDir(id), "transcript-*")); len(left) != 0 {
		t.Errorf("temporary copy left: %v", left)
	}
	docker.NewExec().Stop(context.Background(), launch.ContainerName(id))
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("the launcher did not end")
	}
}
