package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// fakeBinary builds the fakedocker tool once per test and points a runner
// at it.
func fakeBinary(t *testing.T) (*Exec, string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "docker")
	cmd := exec.Command("go", "build", "-o", bin, "github.com/johanrosenkilde/ai-box/internal/tools/fakedocker")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building fakedocker: %v\n%s", err, out)
	}
	log := filepath.Join(dir, "log")
	t.Setenv("FAKEDOCKER_LOG", log)
	return &Exec{Binary: bin}, log
}

func logged(t *testing.T, path string) [][]string {
	t.Helper()
	data, _ := os.ReadFile(path)
	var all [][]string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var rec struct{ Args []string }
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("bad log line %q", line)
		}
		all = append(all, rec.Args)
	}
	return all
}

func TestExecAgainstFakeBinary(t *testing.T) {
	r, log := fakeBinary(t)
	ctx := context.Background()
	t.Setenv("FAKEDOCKER_IMAGES", "have:1")

	if ok, err := r.ImageExists(ctx, "have:1"); err != nil || !ok {
		t.Fatalf("existing image: %v %v", ok, err)
	}
	if ok, err := r.ImageExists(ctx, "gone:1"); err != nil || ok {
		t.Fatalf("missing image: %v %v", ok, err)
	}

	t.Setenv("FAKEDOCKER_RUN_EXIT", "7")
	t.Setenv("FAKEDOCKER_RUN_STDOUT", "hello\n")
	var out bytes.Buffer
	code, err := r.Run(ctx, RunSpec{Args: []string{"run", "--name", "c", "img"}, Env: []string{"SECRET=1"}}, IO{Out: &out})
	if err != nil || code != 7 || out.String() != "hello\n" {
		t.Fatalf("run: code=%d err=%v out=%q", code, err, out.String())
	}

	st, err := r.Inspect(ctx, "c")
	if err != nil || st.ExitCode != 7 || st.Running {
		t.Fatalf("inspect: %+v %v", st, err)
	}

	t.Setenv("FAKEDOCKER_PS", `{"ID":"abc","Names":"ai-box-1","State":"exited","Labels":"ai-box.box=1,ai-box.stealth=1"}`+"\n")
	cs, err := r.List(ctx, map[string]string{"ai-box.box": ""})
	if err != nil || len(cs) != 1 || cs[0].Labels["ai-box.stealth"] != "1" || cs[0].Name != "ai-box-1" {
		t.Fatalf("list: %+v %v", cs, err)
	}

	t.Setenv("FAKEDOCKER_VOLUMES", "v1\nv2\n")
	vs, err := r.ListVolumes(ctx, map[string]string{"ai-box.stealth": "1"})
	if err != nil || !reflect.DeepEqual(vs, []string{"v1", "v2"}) {
		t.Fatalf("volumes: %v %v", vs, err)
	}

	if err := r.CreateVolume(ctx, "v3", map[string]string{"b": "2", "a": "1"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Build(ctx, BuildSpec{Tag: "t:1", ContextDir: "/ctx", Dockerfile: "/ctx/Dockerfile", Args: map[string]string{"X": "y"}}); err != nil {
		t.Fatal(err)
	}

	calls := logged(t, log)
	wantVol := []string{"volume", "create", "--label", "a=1", "--label", "b=2", "v3"}
	wantBuild := []string{"build", "-t", "t:1", "-f", "/ctx/Dockerfile", "--build-arg", "X=y", "/ctx"}
	if !reflect.DeepEqual(calls[len(calls)-2], wantVol) || !reflect.DeepEqual(calls[len(calls)-1], wantBuild) {
		t.Fatalf("calls: %v", calls)
	}
}

func TestExecErrorsMentionStderr(t *testing.T) {
	r, _ := fakeBinary(t)
	t.Setenv("FAKEDOCKER_FAIL", "volume")
	err := r.CreateVolume(context.Background(), "v", nil)
	if err == nil || !strings.Contains(err.Error(), "fake failure") {
		t.Fatalf("err = %v", err)
	}
}

func TestMissingBinary(t *testing.T) {
	r := &Exec{Binary: "/nonexistent/docker"}
	if _, err := r.ImageExists(context.Background(), "x"); err == nil {
		t.Fatalf("expected an error")
	}
	if _, err := r.Run(context.Background(), RunSpec{Args: []string{"run"}}, IO{}); err == nil {
		t.Fatalf("expected an error from Run")
	}
}

func TestFakeRunner(t *testing.T) {
	f := &Fake{}
	ctx := context.Background()
	if ok, _ := f.ImageExists(ctx, "a"); ok {
		t.Fatalf("no images yet")
	}
	f.Build(ctx, BuildSpec{Tag: "a"})
	if ok, _ := f.ImageExists(ctx, "a"); !ok {
		t.Fatalf("built image should exist")
	}
	f.CreateVolume(ctx, "v", map[string]string{"k": "1"})
	if vs, _ := f.ListVolumes(ctx, map[string]string{"k": "1"}); len(vs) != 1 {
		t.Fatalf("volumes = %v", vs)
	}
	if vs, _ := f.ListVolumes(ctx, map[string]string{"k": "2"}); len(vs) != 0 {
		t.Fatalf("label filter ignored: %v", vs)
	}
	f.RunExit = 3
	if code, _ := f.Run(ctx, RunSpec{Args: []string{"run", "x"}}, IO{}); code != 3 {
		t.Fatalf("code = %d", code)
	}
	if n := len(f.CallsTo("Run")); n != 1 {
		t.Fatalf("calls = %d", n)
	}
}

// A real docker binary is refused unless it talks to the test daemon, and a
// refused call doesn't start the binary at all.
func TestExecRefusesTheDefaultDaemon(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "started")
	bin := filepath.Join(dir, "docker")
	// The handshake of the test guard runs the binary with a flag that a real
	// docker rejects.
	script := "#!/bin/sh\n[ \"$1\" = --ai-box-fake-docker ] && exit 1\ntouch " + marker + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("AI_BOX_TEST_DOCKER_HOST", "")
	r := &Exec{Binary: bin}
	ctx := context.Background()
	if _, err := r.ImageExists(ctx, "x"); err == nil {
		t.Error("ImageExists ran against the default daemon")
	}
	if err := r.Build(ctx, BuildSpec{Tag: "x", ContextDir: dir}); err == nil {
		t.Error("Build ran against the default daemon")
	}
	if _, err := r.Run(ctx, RunSpec{Args: []string{"run", "x"}}, IO{}); err == nil {
		t.Error("Run ran against the default daemon")
	}
	if _, err := r.List(ctx, nil); err == nil {
		t.Error("List ran against the default daemon")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the docker binary was started")
	}
}
