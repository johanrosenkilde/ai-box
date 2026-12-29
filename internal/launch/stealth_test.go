package launch

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/policy"
	"github.com/johanrosenkilde/ai-box/internal/status"
)

// isHelper reports whether a recorded docker run is the short container that
// copies files into the stealth volume.
func isHelper(args []string) bool { return len(args) > 1 && args[1] == "--rm" }

func containerRuns(f *docker.Fake) []string {
	var out []string
	for _, c := range f.CallsTo("Run") {
		if !isHelper(c.Args) {
			out = append(out, strings.Join(c.Args, " "))
		}
	}
	return out
}

// onlyEntry returns the id of the single folder in the data folder's boxes.
func entries(t *testing.T, r *rig) []string {
	t.Helper()
	des, err := os.ReadDir(r.p.BoxesDir())
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var ids []string
	for _, d := range des {
		ids = append(ids, d.Name())
	}
	return ids
}

func TestStealthFillsTheVolumeBeforeTheFirstRun(t *testing.T) {
	r := newRig(t, "")
	var order []string
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		if isHelper(s.Args) {
			order = append(order, "helper")
		} else {
			order = append(order, "container")
		}
		return 0, nil
	}
	if _, err := r.l.New(context.Background(), NewRequest{Stealth: true}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, ",") != "helper,container" {
		t.Fatalf("order = %v", order)
	}
	vols := r.fake.CallsTo("CreateVolume")
	if len(vols) != 1 {
		t.Fatalf("CreateVolume calls = %v", vols)
	}
	runs := containerRuns(r.fake)
	if len(runs) != 1 {
		t.Fatalf("runs = %v", runs)
	}
	id := strings.TrimPrefix(vols[0].Args[0], policy.StealthVolumePrefix)
	run := runs[0]
	for _, want := range []string{
		"type=volume,source=" + policy.StealthVolume(id) + ",target=/home/user/.fake,volume-subpath=state/.fake",
		"source=" + r.proj + ",target=/work/proj,readonly",
		"--label ai-box.stealth=1",
		"-e FAKE_TELEMETRY",
	} {
		if !strings.Contains(run, want) {
			t.Errorf("run lacks %q:\n%s", want, run)
		}
	}
	if strings.Contains(run, r.p.Data+"/boxes/"+id+"/state") {
		t.Errorf("the run mounts the data folder's state:\n%s", run)
	}
}

func TestStealthVolumeLabels(t *testing.T) {
	r := newRig(t, "")
	var labels map[string]string
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		if !isHelper(s.Args) {
			for name, l := range r.fake.Volumes {
				labels = l
				_ = name
			}
		}
		return 0, nil
	}
	if _, err := r.l.New(context.Background(), NewRequest{Stealth: true}); err != nil {
		t.Fatal(err)
	}
	id := strings.TrimPrefix(r.fake.CallsTo("CreateVolume")[0].Args[0], policy.StealthVolumePrefix)
	if labels[LabelBox] != id || labels[LabelStealth] != "1" || labels[LabelLauncherPID] == "" || labels[LabelScope] != r.l.Scope() {
		t.Errorf("labels = %v", labels)
	}
}

func TestStealthEntryIsMinimalWhileRunningAndGoneAfter(t *testing.T) {
	r := newRig(t, "")
	var raw map[string]any
	var ids []string
	var during status.Status
	var files []string
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		if isHelper(s.Args) {
			return 0, nil
		}
		ids = entries(t, r)
		data, err := os.ReadFile(filepath.Join(r.p.BoxesDir(), ids[0], "box.json"))
		if err != nil {
			t.Error(err)
			return 0, nil
		}
		json.Unmarshal(data, &raw)
		during, _, _ = status.Read(r.l.Store.StatusDir(ids[0]))
		des, _ := os.ReadDir(filepath.Join(r.p.BoxesDir(), ids[0]))
		for _, d := range des {
			files = append(files, d.Name())
		}
		if !r.l.Store.IsRunning(ids[0]) {
			t.Error("the lock is not held while running")
		}
		return 0, nil
	}
	if _, err := r.l.New(context.Background(), NewRequest{Stealth: true, Title: "private title"}); err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 {
		t.Fatalf("entries while running = %v", ids)
	}
	keys := map[string]bool{}
	for k := range raw {
		keys[k] = true
	}
	want := []string{"schema", "id", "created_at", "harness", "stealth"}
	if len(keys) != len(want) {
		t.Errorf("entry keys = %v", keys)
	}
	for _, k := range want {
		if !keys[k] {
			t.Errorf("entry lacks %s", k)
		}
	}
	if during.State != status.Idle {
		t.Errorf("status while running = %+v", during)
	}
	for _, f := range files {
		if f == "running.json" || f == "state" {
			t.Errorf("entry has %s", f)
		}
	}
	if got := entries(t, r); len(got) != 0 {
		t.Errorf("data folder after exit: %v", got)
	}
	if _, err := os.Stat(r.p.StealthDir()); err == nil {
		if des, _ := os.ReadDir(r.p.StealthDir()); len(des) != 0 {
			t.Errorf("working copy left: %v", des)
		}
	}
	if out := r.stderr.String(); strings.Contains(out, "continue with") || strings.Contains(out, "private title") {
		t.Errorf("stderr = %s", out)
	}
}

func TestStealthRunLeavesTheDataFolderEmpty(t *testing.T) {
	r := newRig(t, "")
	if _, err := r.l.New(context.Background(), NewRequest{Stealth: true}); err != nil {
		t.Fatal(err)
	}
	var left []string
	filepath.WalkDir(r.p.Data, func(p string, d os.DirEntry, err error) error {
		if p != r.p.Data && p != r.p.BoxesDir() && p != r.p.ImagesFile() && p != r.p.ImagesFile()+".lock" {
			left = append(left, p)
		}
		return nil
	})
	if len(left) != 0 {
		t.Errorf("left in the data folder: %v", left)
	}
	if _, err := os.Stat(r.p.RunDir("x")); err == nil {
		t.Error("run folder")
	}
}

func TestStealthVolumeIsRemovedAfterEveryKindOfExit(t *testing.T) {
	cases := []struct {
		name   string
		exit   int
		cancel bool
		fail   bool
	}{{"normal", 0, false, false}, {"error", 9, false, false}, {"cancelled", 0, true, false}, {"docker failure", 0, false, true}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, "")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			r.fake.RunFunc = func(c context.Context, s docker.RunSpec, io docker.IO) (int, error) {
				if isHelper(s.Args) {
					return 0, nil
				}
				if tc.fail {
					return -1, errors.New("docker is gone")
				}
				if tc.cancel {
					cancel()
					return -1, c.Err()
				}
				return tc.exit, nil
			}
			r.l.New(ctx, NewRequest{Stealth: true})
			if len(r.fake.CallsTo("CreateVolume")) != 1 {
				t.Fatal("no volume was created")
			}
			if len(r.fake.Volumes) != 0 {
				t.Errorf("volumes left: %v", r.fake.Volumes)
			}
			if got := entries(t, r); len(got) != 0 {
				t.Errorf("entries left: %v", got)
			}
			if len(r.fake.CallsTo("RemoveVolume")) == 0 || len(r.fake.CallsTo("Remove")) == 0 {
				t.Errorf("calls: %v", r.fake.Calls)
			}
		})
	}
}

func TestStealthRestartReusesTheVolumeAndResumes(t *testing.T) {
	r := newRig(t, "")
	extra := t.TempDir()
	runs := 0
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		if isHelper(s.Args) {
			return 0, nil
		}
		runs++
		id := entries(t, r)[0]
		if runs == 1 {
			// The harness did some work: the status file changed state.
			status.Write(r.l.Store.StatusDir(id), status.Status{State: status.Idle, Since: time.Now().Add(time.Hour), Checked: time.Now()})
			full, err := StealthStore(r.p).Load(id)
			if err != nil {
				t.Error(err)
				return 0, nil
			}
			if !full.Stealth {
				t.Error("the working box is not marked stealth")
			}
			if _, err := StealthStore(r.p).Update(id, func(b *box.Box) {
				b.Mounts = append(b.Mounts, box.Mount{Host: extra, Box: "/work/extra", Mode: "rw"})
			}); err != nil {
				t.Error(err)
			}
			if err := RequestRestart(ctx, r.fake, r.p, id); err != nil {
				t.Error(err)
			}
			return 143, nil
		}
		return 0, nil
	}
	if code, err := r.l.New(context.Background(), NewRequest{Stealth: true}); err != nil || code != 0 {
		t.Fatalf("code=%d err=%v\n%s", code, err, r.stderr)
	}
	cr := containerRuns(r.fake)
	if len(cr) != 2 {
		t.Fatalf("container runs = %d", len(cr))
	}
	if !strings.Contains(cr[0], "fake-harness --session-id") || !strings.Contains(cr[1], "fake-harness --resume") {
		t.Errorf("runs:\n%s\n%s", cr[0], cr[1])
	}
	if !strings.Contains(cr[1], "source="+extra+",target=/work/extra") {
		t.Errorf("second run lacks the new mount:\n%s", cr[1])
	}
	if len(r.fake.CallsTo("CreateVolume")) != 1 || len(r.fake.CallsTo("RemoveVolume")) != 1 {
		t.Errorf("volume calls: create %d, remove %d", len(r.fake.CallsTo("CreateVolume")), len(r.fake.CallsTo("RemoveVolume")))
	}
	if strings.Count(r.stderr.String(), "harness exited") != 1 {
		t.Errorf("stderr:\n%s", r.stderr)
	}
}

func TestStealthRestartWithoutConversationStartsAgain(t *testing.T) {
	r := newRig(t, "")
	runs := 0
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		if isHelper(s.Args) {
			return 0, nil
		}
		runs++
		if runs == 1 {
			id := entries(t, r)[0]
			RequestRestart(ctx, r.fake, r.p, id)
			return 143, nil
		}
		return 0, nil
	}
	if _, err := r.l.New(context.Background(), NewRequest{Stealth: true}); err != nil {
		t.Fatal(err)
	}
	cr := containerRuns(r.fake)
	if len(cr) != 2 || !strings.Contains(cr[1], "--session-id") {
		t.Errorf("runs = %v", cr)
	}
}

func TestStealthBlankBoxWorksInTheVolume(t *testing.T) {
	r := newRig(t, "")
	if _, err := r.l.New(context.Background(), NewRequest{Stealth: true, Blank: true}); err != nil {
		t.Fatal(err)
	}
	run := containerRuns(r.fake)[0]
	id := strings.TrimPrefix(r.fake.CallsTo("CreateVolume")[0].Args[0], policy.StealthVolumePrefix)
	if !strings.Contains(run, "type=volume,source="+policy.StealthVolume(id)+",target=/work/blank,volume-subpath=work") {
		t.Errorf("run:\n%s", run)
	}
	if strings.Contains(run, r.proj) {
		t.Errorf("the current folder is mounted:\n%s", run)
	}
}

func TestStealthRefusesWritableProfileMountsAndCleansUp(t *testing.T) {
	r := newRig(t, "[profiles.default]\nharness = \"fake\"\n[profiles.default.mounts]\n\"~/w\" = { file = \""+t.TempDir()+"\", mode = \"rw\" }\n")
	_, err := r.l.New(context.Background(), NewRequest{Stealth: true})
	if err == nil || !strings.Contains(err.Error(), "stealth") {
		t.Fatalf("err = %v", err)
	}
	if len(r.fake.CallsTo("CreateVolume")) != 0 || len(r.fake.CallsTo("Run")) != 0 {
		t.Errorf("calls: %v", r.fake.Calls)
	}
	if got := entries(t, r); len(got) != 0 {
		t.Errorf("entries left: %v", got)
	}
}

func TestStealthExplicitReadWriteMountIsAllowed(t *testing.T) {
	r := newRig(t, "")
	extra := t.TempDir()
	if _, err := r.l.New(context.Background(), NewRequest{Stealth: true, Mounts: []string{extra + ":rw"}}); err != nil {
		t.Fatal(err)
	}
	if run := containerRuns(r.fake)[0]; !strings.Contains(run, "source="+extra+",target=") || strings.Contains(run, "source="+extra+",target=/work/"+filepath.Base(extra)+",readonly") {
		t.Errorf("run:\n%s", run)
	}
}

func TestStealthSweepRemovesOrphansOnly(t *testing.T) {
	r := newRig(t, "")
	dead := "11111111-1111-4111-8111-111111111111"
	live := "22222222-2222-4222-8222-222222222222"
	foreign := "33333333-3333-4333-8333-333333333333"
	mine := map[string]string{LabelStealth: "1", LabelScope: r.l.Scope()}
	r.fake.Volumes = map[string]map[string]string{
		policy.StealthVolume(dead):    mine,
		policy.StealthVolume(live):    mine,
		policy.StealthVolume(foreign): {LabelStealth: "1", LabelScope: "other"},
	}
	r.fake.Containers = map[string]docker.Container{
		"deadc": {ID: "deadc", Name: ContainerName(dead), Labels: map[string]string{LabelBox: dead, LabelStealth: "1", LabelScope: r.l.Scope()}},
		"livec": {ID: "livec", Name: ContainerName(live), Labels: map[string]string{LabelBox: live, LabelStealth: "1", LabelScope: r.l.Scope()}},
	}
	for _, id := range []string{dead, live} {
		if err := r.l.Store.CreateStealthEntry(id, "fake"); err != nil {
			t.Fatal(err)
		}
	}
	lock, err := r.l.Store.Lock(live)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()

	r.l.sweepContainers(context.Background())

	if _, ok := r.fake.Volumes[policy.StealthVolume(dead)]; ok {
		t.Error("the volume of a gone launcher is still there")
	}
	if _, ok := r.fake.Volumes[policy.StealthVolume(live)]; !ok {
		t.Error("the volume of a live launcher was removed")
	}
	if _, ok := r.fake.Volumes[policy.StealthVolume(foreign)]; !ok {
		t.Error("a volume of another data folder was removed")
	}
	if _, ok := r.fake.Containers["deadc"]; ok {
		t.Error("the container of a gone launcher is still there")
	}
	if _, ok := r.fake.Containers["livec"]; !ok {
		t.Error("the container of a live launcher was removed")
	}
	got := entries(t, r)
	if len(got) != 1 || got[0] != live {
		t.Errorf("entries = %v", got)
	}
}
