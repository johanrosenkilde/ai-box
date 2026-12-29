package launch

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/github"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	_ "github.com/johanrosenkilde/ai-box/internal/harness/fake"
	"github.com/johanrosenkilde/ai-box/internal/image"
	"github.com/johanrosenkilde/ai-box/internal/paths"
	"github.com/johanrosenkilde/ai-box/internal/policy"
	"github.com/johanrosenkilde/ai-box/internal/status"
)

type rig struct {
	l      *Launcher
	fake   *docker.Fake
	stderr *bytes.Buffer
	proj   string
	p      paths.Paths
}

func newRig(t *testing.T, configToml string) *rig {
	t.Helper()
	root := t.TempDir()
	p := paths.Paths{Data: filepath.Join(root, "data"), Config: filepath.Join(root, "config"), Cache: filepath.Join(root, "cache")}
	proj := filepath.Join(root, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	if configToml == "" {
		configToml = "[profiles.default]\nharness = \"fake\"\n"
	}
	cfg, err := config.Parse([]byte(configToml), p.Config)
	if err != nil {
		t.Fatal(err)
	}
	fake := &docker.Fake{Images: map[string]bool{}}
	stderr := &bytes.Buffer{}
	l := &Launcher{
		Paths: p, Store: box.NewStore(p.BoxesDir()), Docker: fake, Config: cfg,
		Images:  &image.Builder{Runner: fake, Paths: p},
		Host:    harness.HostInfo{Home: filepath.Join(root, "home"), UID: 501, GID: 20},
		HostEnv: map[string]string{"TERM": "xterm", "SECRET_HOST_VAR": "nope"},
		Cwd:     proj, Stdin: strings.NewReader(""), Stdout: &bytes.Buffer{}, Stderr: stderr,
	}
	l.Git = func(ctx context.Context, dir string, args ...string) (string, error) {
		return "", errors.New("git is not available in tests")
	}
	return &rig{l: l, fake: fake, stderr: stderr, proj: proj, p: p}
}

func (r *rig) onlyBox(t *testing.T) *box.Box {
	t.Helper()
	all, err := r.l.Store.List()
	if err != nil || len(all) != 1 {
		t.Fatalf("boxes = %v, err = %v", all, err)
	}
	return all[0]
}

func TestNewBoxRunsAndRemovesTheContainer(t *testing.T) {
	r := newRig(t, "")
	code, err := r.l.New(context.Background(), NewRequest{Title: "t"})
	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	b := r.onlyBox(t)
	if b.Primary.Host != r.proj || b.Primary.Box != "/work/proj" || b.Title != "t" || b.TitleSource != box.TitleFromUser {
		t.Fatalf("box = %+v", b)
	}
	runs := r.fake.CallsTo("Run")
	if len(runs) != 1 {
		t.Fatalf("runs = %v", runs)
	}
	cmd := strings.Join(runs[0].Args, " ")
	if !strings.Contains(cmd, "fake-harness --session-id "+b.SessionID) {
		t.Errorf("run = %s", cmd)
	}
	if len(r.fake.CallsTo("Remove")) == 0 {
		t.Error("container was not removed")
	}
	if r.l.Store.IsRunning(b.ID) {
		t.Error("lock is still held")
	}
	if !strings.Contains(r.stderr.String(), "harness exited normally (code 0)") {
		t.Errorf("stderr = %s", r.stderr)
	}
}

func TestExitCodeIsPassedThrough(t *testing.T) {
	r := newRig(t, "")
	r.fake.RunExit = 7
	code, err := r.l.New(context.Background(), NewRequest{})
	if err != nil || code != 7 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	if !strings.Contains(r.stderr.String(), "harness exited with code 7") {
		t.Errorf("stderr = %s", r.stderr)
	}
}

func TestResumeOfRunningBoxFails(t *testing.T) {
	r := newRig(t, "")
	var inner error
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		b := r.onlyBox(t)
		_, inner = r.l.Resume(ctx, ResumeRequest{Box: b.ID})
		return 0, nil
	}
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	if inner == nil || !strings.Contains(inner.Error(), "already running") {
		t.Fatalf("inner = %v", inner)
	}
}

func TestResumeUsesTheSession(t *testing.T) {
	r := newRig(t, "")
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		b := r.onlyBox(t)
		dir := filepath.Join(r.l.Store.StateDir(b.ID), ".fake")
		os.WriteFile(filepath.Join(dir, b.SessionID+".jsonl"), []byte(`{"role":"user","text":"first words"}`+"\n"), 0o644)
		return 0, nil
	}
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	b := r.onlyBox(t)
	if b.Title != "first words" {
		t.Errorf("title = %q", b.Title)
	}
	r.fake.RunFunc = nil
	if _, err := r.l.Resume(context.Background(), ResumeRequest{Box: b.ID[:6]}); err != nil {
		t.Fatal(err)
	}
	runs := r.fake.CallsTo("Run")
	last := strings.Join(runs[len(runs)-1].Args, " ")
	if !strings.Contains(last, "fake-harness --resume "+b.SessionID) {
		t.Errorf("resume run = %s", last)
	}
}

func TestLeftoverContainersAreRemoved(t *testing.T) {
	r := newRig(t, "")
	r.fake.Containers = map[string]docker.Container{
		"old":     {ID: "old", Name: "ai-box-old", Labels: map[string]string{LabelBox: "11111111-1111-4111-8111-111111111111", LabelScope: r.l.Scope()}},
		"foreign": {ID: "foreign", Name: "ai-box-foreign", Labels: map[string]string{LabelBox: "22222222-2222-4222-8222-222222222222", LabelScope: "other"}},
	}
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range r.fake.CallsTo("Remove") {
		if c.Args[0] == "old" {
			found = true
		}
		if c.Args[0] == "foreign" {
			t.Errorf("removed a container of another data folder")
		}
	}
	if !found {
		t.Errorf("calls = %v", r.fake.Calls)
	}
}

func TestFailedLaunchLeavesNoBox(t *testing.T) {
	r := newRig(t, "")
	r.fake.Errors = map[string]error{"Build": errors.New("no network")}
	if _, err := r.l.New(context.Background(), NewRequest{}); err == nil {
		t.Fatal("expected an error")
	}
	all, _ := r.l.Store.List()
	if len(all) != 0 {
		t.Fatalf("boxes left: %v", all)
	}
}

func TestBlankBoxHasItsOwnFolder(t *testing.T) {
	r := newRig(t, "")
	if _, err := r.l.New(context.Background(), NewRequest{Blank: true}); err != nil {
		t.Fatal(err)
	}
	b := r.onlyBox(t)
	if b.Primary.Host != r.l.Store.WorkDir(b.ID) || b.Primary.Box != "/work/blank" {
		t.Fatalf("primary = %+v", b.Primary)
	}
	if !strings.Contains(r.stderr.String(), b.Primary.Host) {
		t.Errorf("work folder not reported: %s", r.stderr)
	}
}

func TestResumeProfileMustKeepTheHarness(t *testing.T) {
	r := newRig(t, "[profiles.default]\nharness = \"fake\"\n[profiles.other]\nharness = \"claude\"\n")
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	b := r.onlyBox(t)
	_, err := r.l.Resume(context.Background(), ResumeRequest{Box: b.ID, Profile: "other"})
	if err == nil || !strings.Contains(err.Error(), "harness") {
		t.Fatalf("err = %v", err)
	}
}

func TestStatusFileIsStoppedAfterEveryKindOfExit(t *testing.T) {
	cases := []struct {
		name   string
		exit   int
		cancel bool
	}{{"normal", 0, false}, {"error", 9, false}, {"cancelled", 0, true}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, "")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var during status.Status
			r.fake.RunFunc = func(c context.Context, s docker.RunSpec, io docker.IO) (int, error) {
				b := r.onlyBox(t)
				during, _, _ = status.Read(r.l.Store.StatusDir(b.ID))
				if tc.cancel {
					cancel()
					return -1, c.Err()
				}
				return tc.exit, nil
			}
			r.l.New(ctx, NewRequest{})
			b := r.onlyBox(t)
			if during.State != status.Idle {
				t.Errorf("status while running = %+v", during)
			}
			st, ok, err := status.Read(r.l.Store.StatusDir(b.ID))
			if err != nil || !ok || st.State != status.Stopped {
				t.Fatalf("status after exit = %+v ok=%v err=%v", st, ok, err)
			}
			if st.Session != b.SessionID {
				t.Errorf("session = %q", st.Session)
			}
		})
	}
}

func TestStatusMountAndHookEnvReachTheContainer(t *testing.T) {
	r := newRig(t, "")
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	b := r.onlyBox(t)
	args := strings.Join(r.fake.CallsTo("Run")[0].Args, " ")
	if !strings.Contains(args, "source="+r.l.Store.StatusDir(b.ID)+",target=/run/ai-box/status") {
		t.Errorf("no status mount in %s", args)
	}
	if !strings.Contains(args, "-e FAKE_STATUS_HOOKS") || !strings.Contains(args, "-e AI_BOX_SESSION") {
		t.Errorf("no hook env in %s", args)
	}
}

func TestPollUpdatesStatusAndLastActive(t *testing.T) {
	r := newRig(t, "")
	ticks := make(chan time.Time)
	r.l.Status.Tick = func(time.Duration) (<-chan time.Time, func()) { return ticks, func() {} }
	var during status.Status
	r.fake.RunFunc = func(c context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		b := r.onlyBox(t)
		before := b.LastActiveAt
		time.Sleep(10 * time.Millisecond)
		os.WriteFile(filepath.Join(r.l.Store.StateDir(b.ID), ".fake", "status"), []byte("busy\n"), 0o644)
		ticks <- time.Now()
		ticks <- time.Now() // returns once the first poll is done
		during, _, _ = status.Read(r.l.Store.StatusDir(b.ID))
		if !r.onlyBox(t).LastActiveAt.After(before) {
			t.Errorf("last_active_at did not change on the state change")
		}
		return 0, nil
	}
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	if during.State != status.Busy {
		t.Fatalf("status = %+v", during)
	}
}

func TestPromptIsComposedAndMounted(t *testing.T) {
	r := newRig(t, "[profiles.default]\nharness = \"fake\"\n[profiles.default.prompt]\ntext = \"Prefer small commits.\"\n")
	home := r.l.Host.Home
	os.MkdirAll(filepath.Join(home, "notes"), 0o755)
	os.WriteFile(filepath.Join(home, ".fake-instructions.md"), []byte("Be brief.\n@~/notes/style.md\n"), 0o644)
	os.WriteFile(filepath.Join(home, "notes", "style.md"), []byte("Style.\n"), 0o644)

	var prompt string
	var args []string
	r.fake.RunFunc = func(c context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		args = s.Args
		for i, a := range s.Args {
			if strings.Contains(a, "target=/home/user/.fake/prompt.md") {
				src := strings.Split(strings.Split(a, "source=")[1], ",")[0]
				data, err := os.ReadFile(src)
				if err != nil {
					t.Error(err)
				}
				prompt = string(data)
				_ = i
			}
		}
		return 0, nil
	}
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"/work/proj", "(read-write)", "Be brief.", "Prefer small commits."} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "target=/home/user/notes/style.md,readonly") {
		t.Errorf("imported file is not mounted: %s", joined)
	}
}

type countingProvider struct {
	calls int
	reqs  []github.TokenRequest
}

func (p *countingProvider) Token(_ context.Context, req github.TokenRequest) (github.Token, bool, error) {
	p.calls++
	p.reqs = append(p.reqs, req)
	return github.Token{Value: "ghp_testtoken"}, true, nil
}

func hasEnv(s docker.RunSpec, kv string) bool {
	for _, e := range s.Env {
		if e == kv {
			return true
		}
	}
	return false
}

func envNames(s docker.RunSpec) string {
	var names []string
	for _, e := range s.Env {
		names = append(names, strings.SplitN(e, "=", 2)[0])
	}
	return strings.Join(names, " ")
}

func TestOnlyNamedHostVariablesAreForwarded(t *testing.T) {
	r := newRig(t, "[profiles.default]\nharness = \"fake\"\nforward_env = [\"EXTRA_*\"]\n")
	r.l.HostEnv["EXTRA_ONE"] = "1"
	r.l.HostEnv["OTHER"] = "2"
	var spec docker.RunSpec
	r.fake.RunFunc = func(c context.Context, s docker.RunSpec, io docker.IO) (int, error) { spec = s; return 0, nil }
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	if !hasEnv(spec, "TERM=xterm") || !hasEnv(spec, "EXTRA_ONE=1") {
		t.Errorf("env names: %s", envNames(spec))
	}
	if hasEnv(spec, "SECRET_HOST_VAR=nope") || hasEnv(spec, "OTHER=2") {
		t.Errorf("unlisted variable reached the container: %s", envNames(spec))
	}
}

func TestGitIdentityComesFromTheHost(t *testing.T) {
	r := newRig(t, "")
	r.l.Git = func(ctx context.Context, dir string, args ...string) (string, error) {
		switch args[len(args)-1] {
		case "user.name":
			return "Test User", nil
		case "user.email":
			return "test@example.com", nil
		}
		return "", errors.New("no")
	}
	var spec docker.RunSpec
	r.fake.RunFunc = func(c context.Context, s docker.RunSpec, io docker.IO) (int, error) { spec = s; return 0, nil }
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	for _, kv := range []string{"GIT_AUTHOR_NAME=Test User", "GIT_COMMITTER_NAME=Test User", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_EMAIL=test@example.com"} {
		if !hasEnv(spec, kv) {
			t.Errorf("missing %s in %s", kv, envNames(spec))
		}
	}
}

func TestGitHubTokenFromProvider(t *testing.T) {
	r := newRig(t, "")
	prov := &countingProvider{}
	r.l.GitHub = prov
	r.l.Git = func(ctx context.Context, dir string, args ...string) (string, error) {
		if args[0] == "remote" && dir == r.proj {
			return "git@github.com:owner/repo.git", nil
		}
		return "", errors.New("no")
	}
	var spec docker.RunSpec
	var gitconfig, token []byte
	r.fake.RunFunc = func(c context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		spec = s
		for _, a := range s.Args {
			if strings.Contains(a, "target=/run/ai-box/github") {
				dir := strings.Split(strings.Split(a, "source=")[1], ",")[0]
				gitconfig, _ = os.ReadFile(filepath.Join(dir, "gitconfig"))
				token, _ = os.ReadFile(filepath.Join(dir, "token"))
			}
		}
		return 0, nil
	}
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	if prov.calls != 1 || len(prov.reqs[0].Repos) != 1 || prov.reqs[0].Repos[0] != "owner/repo" {
		t.Fatalf("provider requests: %+v", prov.reqs)
	}
	if !hasEnv(spec, "GITHUB_TOKEN=ghp_testtoken") || !hasEnv(spec, "GIT_CONFIG_GLOBAL=/run/ai-box/github/gitconfig") {
		t.Errorf("env names: %s", envNames(spec))
	}
	if string(token) != "ghp_testtoken" || !strings.Contains(string(gitconfig), `credential "https://github.com"`) {
		t.Errorf("token=%q gitconfig=%q", token, gitconfig)
	}
	if strings.Contains(strings.Join(spec.Args, " "), "ghp_testtoken") {
		t.Error("the token is in the docker argv")
	}
}

func TestProviderIsSkippedWhenProfileSetsGitHubToken(t *testing.T) {
	r := newRig(t, "[profiles.default]\nharness = \"fake\"\n[profiles.default.env]\nGITHUB_TOKEN = \"from-profile\"\n")
	prov := &countingProvider{}
	r.l.GitHub = prov
	var spec docker.RunSpec
	r.fake.RunFunc = func(c context.Context, s docker.RunSpec, io docker.IO) (int, error) { spec = s; return 0, nil }
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	if prov.calls != 0 {
		t.Error("the provider was asked")
	}
	if !hasEnv(spec, "GITHUB_TOKEN=from-profile") {
		t.Errorf("env names: %s", envNames(spec))
	}
}

func TestStealthGetsNoProviderToken(t *testing.T) {
	r := newRig(t, "")
	prov := &countingProvider{}
	r.l.GitHub = prov
	ln := &launch{
		b:       &box.Box{ID: "11111111-1111-4111-8111-111111111111"},
		prof:    &config.Resolved{Env: map[string]config.Entry{}},
		pol:     policy.Policy{Stealth: true},
		secrets: map[string]string{},
	}
	ms, env, err := r.l.githubFiles(context.Background(), ln, harness.LaunchContext{RunDir: t.TempDir()}, nil)
	if err != nil || len(ms) != 0 || len(env) != 0 || prov.calls != 0 {
		t.Fatalf("mounts=%v env=%v calls=%d err=%v", ms, env, prov.calls, err)
	}
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestRepoIsDetectedAtLaunchAndAtExit(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	r := newRig(t, "")
	r.l.Git = nil // the real git
	gitIn(t, r.proj, "init", "-q")
	var during *box.Repo
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		during = r.onlyBox(t).Repo
		gitIn(t, r.proj, "remote", "add", "origin", "git@github.com:o/n.git")
		return 0, nil
	}
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	if during == nil || *during != (box.Repo{ID: "proj", Source: box.RepoRoot}) {
		t.Errorf("repo at launch = %v", during)
	}
	b := r.onlyBox(t)
	if b.Repo == nil || *b.Repo != (box.Repo{ID: "github.com/o/n", Source: box.RepoRemote}) {
		t.Fatalf("repo after exit = %v", b.Repo)
	}

	// A resume detects the repo again.
	gitIn(t, r.proj, "remote", "set-url", "origin", "https://example.org/x/y.git")
	r.fake.RunFunc = func(ctx context.Context, s docker.RunSpec, io docker.IO) (int, error) {
		during = r.onlyBox(t).Repo
		return 0, nil
	}
	if _, err := r.l.Resume(context.Background(), ResumeRequest{Box: b.ID}); err != nil {
		t.Fatal(err)
	}
	if during == nil || during.ID != "example.org/x/y" {
		t.Errorf("repo at resume = %v", during)
	}
}

func TestRepoFallsBackToTheFolderName(t *testing.T) {
	r := newRig(t, "") // git always fails
	if _, err := r.l.New(context.Background(), NewRequest{}); err != nil {
		t.Fatal(err)
	}
	if b := r.onlyBox(t); b.Repo == nil || *b.Repo != (box.Repo{ID: "proj", Source: box.RepoFolder}) {
		t.Errorf("repo = %v", b.Repo)
	}
}

func TestBlankBoxHasNoRepoAndMissingFolderKeepsIt(t *testing.T) {
	r := newRig(t, "")
	if _, err := r.l.New(context.Background(), NewRequest{Blank: true}); err != nil {
		t.Fatal(err)
	}
	if b := r.onlyBox(t); b.Repo != nil {
		t.Errorf("blank box repo = %v", b.Repo)
	}
	b := &box.Box{Primary: box.Mount{Host: filepath.Join(r.proj, "gone")}, Repo: &box.Repo{ID: "keep", Source: box.RepoRoot}}
	r.l.RefreshRepo(context.Background(), b)
	if b.Repo.ID != "keep" {
		t.Errorf("repo = %v", b.Repo)
	}
}
