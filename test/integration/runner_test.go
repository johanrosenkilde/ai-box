//go:build docker

package integration

import (
	"context"
	"testing"
)

// TestRunnerVolumesAndImages confirms the behaviour that the fake Runner
// imitates.
func TestRunnerVolumesAndImages(t *testing.T) {
	r := requireDocker(t)
	ctx := context.Background()
	name := "ai-box-test-volume"
	labels := map[string]string{"ai-box.box": "test", "ai-box.stealth": "1"}
	r.RemoveVolume(ctx, name)
	if err := r.CreateVolume(ctx, name, labels); err != nil {
		t.Fatal(err)
	}
	defer r.RemoveVolume(ctx, name)
	vs, err := r.ListVolumes(ctx, map[string]string{"ai-box.stealth": "1", "ai-box.box": "test"})
	if err != nil || len(vs) != 1 || vs[0] != name {
		t.Fatalf("volumes = %v err=%v", vs, err)
	}
	if err := r.RemoveVolume(ctx, name); err != nil {
		t.Fatal(err)
	}
	if err := r.RemoveVolume(ctx, name); err != nil {
		t.Fatalf("removing a missing volume should not fail: %v", err)
	}
	if ok, err := r.ImageExists(ctx, "ai-box-no-such-image:0"); err != nil || ok {
		t.Fatalf("missing image: ok=%v err=%v", ok, err)
	}
	// The test daemon starts without images.
	if out, err := dockerCmd("pull", "-q", "node:lts-bookworm-slim").CombinedOutput(); err != nil {
		t.Fatalf("pulling the image: %v\n%s", err, out)
	}
	if ok, err := r.ImageExists(ctx, "node:lts-bookworm-slim"); err != nil || !ok {
		t.Fatalf("present image: ok=%v err=%v", ok, err)
	}
	if err := r.Remove(ctx, "ai-box-no-such-container"); err != nil {
		t.Fatalf("removing a missing container should not fail: %v", err)
	}
}
