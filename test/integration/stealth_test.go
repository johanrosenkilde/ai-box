//go:build docker

package integration

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/image"
	"github.com/johanrosenkilde/ai-box/internal/launch"
	"github.com/johanrosenkilde/ai-box/internal/policy"
	"github.com/johanrosenkilde/ai-box/internal/status"
)

// scopeFilter selects the Docker objects of one test rig.
func scopeFilter(f *fakeRig) string { return "label=" + launch.LabelScope + "=" + f.l.Scope() }

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for range 240 {
		if cond() {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

// TestStealthBoxCannotWriteAndLeavesNothing runs a stealth box with the fake
// harness. The primary folder is read-only, the conversation is in a labelled
// volume while the box runs, and the container, the volume and the entry are
// gone after the container is stopped.
func TestStealthBoxCannotWriteAndLeavesNothing(t *testing.T) {
	f := newFakeRig(t, "[profiles.default.env]\nFAKE_SLEEP = \"120\"\nFAKE_WRITE = \"/work/proj/new-file\"\n")
	type result struct {
		code int
		err  error
	}
	done := make(chan result, 1)
	go func() {
		code, err := f.l.New(context.Background(), launch.NewRequest{Stealth: true})
		done <- result{code, err}
	}()
	var id string
	waitUntil(t, "the write result", func() bool {
		all, _ := f.l.Store.List()
		if len(all) != 1 || !all[0].Stealth {
			return false
		}
		id = all[0].ID
		data, err := os.ReadFile(filepath.Join(f.l.Store.StatusDir(id), "write-result"))
		return err == nil && len(data) > 0
	})
	data, _ := os.ReadFile(filepath.Join(f.l.Store.StatusDir(id), "write-result"))
	if got := strings.TrimSpace(string(data)); got != "denied" {
		t.Errorf("write to the primary folder: %q", got)
	}
	if _, err := os.Stat(filepath.Join(f.proj, "new-file")); err == nil {
		t.Error("a file appeared in the primary folder")
	}
	vol := policy.StealthVolume(id)
	if got := dockerOut("volume", "ls", "-q", "--filter", scopeFilter(f), "--filter", "label=ai-box.stealth=1"); got != vol {
		t.Errorf("labelled volumes = %q, want %q", got, vol)
	}
	name := launch.ContainerName(id)
	if got := dockerOut("exec", name, "cat", "/home/user/.fake/invocations"); !strings.HasPrefix(got, "new ") {
		t.Errorf("the conversation is not in the container: %q", got)
	}
	if entries, _ := os.ReadDir(f.p.BoxesDir()); len(entries) != 1 {
		t.Errorf("entries while running: %v", entries)
	}

	if err := docker.NewExec().Stop(context.Background(), name); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("the launcher did not end")
	}
	if got := dockerOut("volume", "ls", "-q", "--filter", scopeFilter(f)); got != "" {
		t.Errorf("volume left: %q", got)
	}
	if got := dockerOut("ps", "-a", "-q", "--filter", scopeFilter(f)); got != "" {
		t.Errorf("container left: %q", got)
	}
	if entries, _ := os.ReadDir(f.p.BoxesDir()); len(entries) != 0 {
		t.Errorf("entries after exit: %v", entries)
	}
}

// TestStealthSweepRemovesLeftoversOfAGoneLauncher plants a container and a
// volume as a crashed launcher leaves them, and checks that the next launch
// removes them. The objects carry the scope label of this test's data folder,
// so no other ai-box object is touched.
func TestStealthSweepRemovesLeftoversOfAGoneLauncher(t *testing.T) {
	f := newFakeRig(t, "")
	if _, err := f.l.New(context.Background(), launch.NewRequest{Stealth: true}); err != nil {
		t.Fatal(err)
	}
	st, err := image.LoadState(f.p.ImagesFile())
	tag := ""
	for repo, tags := range st.Tags {
		if strings.HasSuffix(repo, "fake") && len(tags) > 0 {
			tag = tags[0]
		}
	}
	if err != nil || tag == "" {
		t.Fatalf("no fake image tag: %+v %v", st, err)
	}
	id := uuid.NewString()
	labels := []string{
		"--label", launch.LabelBox + "=" + id,
		"--label", launch.LabelStealth + "=1",
		"--label", launch.LabelScope + "=" + f.l.Scope(),
	}
	vol := policy.StealthVolume(id)
	t.Cleanup(func() {
		dockerOut("rm", "-f", launch.ContainerName(id))
		dockerOut("volume", "rm", "-f", vol)
	})
	if out := dockerOut(append([]string{"volume", "create"}, append(labels, vol)...)...); out != vol {
		t.Fatalf("volume create: %q", out)
	}
	if out := dockerOut(append([]string{"create", "--name", launch.ContainerName(id)}, append(labels, tag, "true")...)...); out == "" {
		t.Fatal("container create failed")
	}

	if _, err := f.l.New(context.Background(), launch.NewRequest{Stealth: true}); err != nil {
		t.Fatal(err)
	}
	if got := dockerOut("volume", "ls", "-q", "--filter", scopeFilter(f)); got != "" {
		t.Errorf("volume left: %q", got)
	}
	if got := dockerOut("ps", "-a", "-q", "--filter", scopeFilter(f)); got != "" {
		t.Errorf("container left: %q", got)
	}
}

// TestStealthRestartResumesTheSameConversation restarts a running stealth
// box the way the F1 menu does and checks that the second container sees the
// first one's conversation in the reused volume and resumes it.
func TestStealthRestartResumesTheSameConversation(t *testing.T) {
	f := newFakeRig(t, "[profiles.default.env]\nFAKE_SLEEP = \"120\"\nFAKE_BUSY = \"1\"\nFAKE_STATUS_HOOKS = \"1\"\n")
	done := make(chan error, 1)
	go func() {
		_, err := f.l.New(context.Background(), launch.NewRequest{Stealth: true})
		done <- err
	}()
	var id string
	invocations := func() string {
		if id == "" {
			return ""
		}
		return dockerOut("exec", launch.ContainerName(id), "cat", "/home/user/.fake/invocations")
	}
	containerID := func() string {
		return dockerOut("inspect", "--format", "{{.Id}}", launch.ContainerName(id))
	}
	waitUntil(t, "the first conversation", func() bool {
		all, _ := f.l.Store.List()
		if len(all) == 1 {
			id = all[0].ID
		}
		// The harness reports busy for a second, then idle.
		st, ok, _ := statusOf(f, id)
		return strings.HasPrefix(invocations(), "new ") && ok && st == "idle" && workDone(f, id)
	})
	first := containerID()
	if err := launch.RequestRestart(context.Background(), docker.NewExec(), f.p, id); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the second container", func() bool {
		c := containerID()
		return c != "" && c != first && strings.Contains(invocations(), "resume")
	})
	lines := strings.Split(strings.TrimSpace(invocations()), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "new ") || !strings.HasPrefix(lines[1], "resume ") ||
		strings.TrimPrefix(lines[0], "new ") != strings.TrimPrefix(lines[1], "resume ") {
		t.Errorf("invocations = %q", lines)
	}
	if got := dockerOut("volume", "ls", "-q", "--filter", scopeFilter(f)); got != policy.StealthVolume(id) {
		t.Errorf("volumes = %q", got)
	}
	if err := docker.NewExec().Stop(context.Background(), launch.ContainerName(id)); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("the launcher did not end")
	}
	if got := dockerOut("volume", "ls", "-q", "--filter", scopeFilter(f)); got != "" {
		t.Errorf("volume left: %q", got)
	}
}

func statusOf(f *fakeRig, id string) (string, bool, error) {
	if id == "" {
		return "", false, nil
	}
	st, ok, err := status.Read(f.l.Store.StatusDir(id))
	return st.State, ok, err
}

// workDone reports whether the harness has worked: the status file's last
// change is older than its heartbeat, which the launcher's first poll sets
// after the harness's busy and idle hooks have run.
func workDone(f *fakeRig, id string) bool {
	st, ok, _ := status.Read(f.l.Store.StatusDir(id))
	return ok && st.Checked.Sub(st.Since) > time.Second/2
}
