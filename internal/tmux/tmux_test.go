package tmux

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/testguard"
	"github.com/johanrosenkilde/ai-box/internal/testutil"
)

func TestConfigGolden(t *testing.T) {
	got, err := Config(ConfigOptions{BoxID: "6f1c2b0e-3d4a-4c1e-9a77-0b5e8f2d9c11", Self: "/opt/ai box/ai-box"})
	if err != nil {
		t.Fatal(err)
	}
	testutil.Golden(t, "tmux-config.golden", got, nil)
}

func TestConfigRefusesCharactersThatBreakQuoting(t *testing.T) {
	for _, self := range []string{"/a'b/ai-box", `/a"b`, "/a$b", "/a#b", "/a\\b"} {
		if _, err := Config(ConfigOptions{BoxID: "x", Self: self}); err == nil {
			t.Errorf("accepted %q", self)
		}
	}
}

func TestParseVersion(t *testing.T) {
	for _, c := range []struct {
		in   string
		ok   bool
		fail bool
	}{
		{"tmux 3.8\n", true, false}, {"tmux 3.2a", true, false}, {"tmux 3.1c", false, false},
		{"tmux next-3.5", true, false}, {"tmux 2.9", false, false}, {"tmux 4.0", true, false}, {"nonsense", false, true},
	} {
		maj, min, err := ParseVersion(c.in)
		if (err != nil) != c.fail {
			t.Errorf("%q: err = %v", c.in, err)
			continue
		}
		if err == nil && VersionOK(maj, min) != c.ok {
			t.Errorf("%q: %d.%d ok = %v", c.in, maj, min, !c.ok)
		}
	}
}

func TestStatusLine(t *testing.T) {
	b := &box.Box{Title: "Fix #[bold] the\nbug", Profile: "default", Primary: box.Mount{Host: "/home/u/code/x"}}
	if got, want := StatusLine(b, "busy"), "Fix ##[bold] the bug | x | default | busy"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	b.Title, b.ID = "", "6f1c2b0e-3d4a-4c1e-9a77-0b5e8f2d9c11"
	if got := StatusLine(b, ""); got != "6f1c2b0e | x | default" {
		t.Errorf("got %q", got)
	}
	b.Title = strings.Repeat("a", 100)
	if n := len([]rune(Title(b))); n != box.MaxDisplayTitle {
		t.Errorf("title length %d", n)
	}
}

func TestEnvFileQuotesValues(t *testing.T) {
	got := EnvFile([]string{"B=it's", "A=x y"})
	if want := "export A='x y'\nexport B='it'\\''s'\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func requireTmux(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux is not installed")
	}
	if Available(context.Background(), p) != nil {
		t.Skip("tmux is older than 3.2")
	}
	return p
}

// fakeDocker is a script that stands in for the docker executable. It writes
// its arguments to a file and exits with the code in $FAKE_CODE.
func fakeDocker(t *testing.T, dir string) string {
	t.Helper()
	p := filepath.Join(dir, "docker")
	script := "#!/bin/sh\n[ \"$1\" = " + testguard.FakeFlag + " ] && echo " + testguard.FakeHandshake + " && exit 0\necho \"ran $*\"\nprintf '%s\\n' \"$*\" >> " + filepath.Join(dir, "calls") + "\nexit \"${FAKE_CODE:-0}\"\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSessionRunsRestartsAndKeepsTheScreenOfAFailure(t *testing.T) {
	tmuxBin := requireTmux(t)
	dir := t.TempDir()
	// A short path keeps the tmux socket name valid; the server name is
	// unique to this test.
	s := New(Options{
		Tmux: tmuxBin, Docker: fakeDocker(t, dir), Self: "/bin/true", BoxID: "ts" + filepath.Base(dir),
		Dir: filepath.Join(dir, "tmux"), Cwd: dir, Env: testEnv(t),
	})
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	code, err := s.Run(ctx, docker.RunSpec{Args: []string{"run", "one"}, Env: []string{"FAKE_CODE=0"}})
	if err != nil || code != 0 {
		t.Fatalf("first run: code %d err %v", code, err)
	}
	code, err = s.Run(ctx, docker.RunSpec{Args: []string{"run", "two"}, Env: []string{"FAKE_CODE=5"}})
	if err != nil || code != 5 {
		t.Fatalf("second run: code %d err %v", code, err)
	}
	screen := s.Close()
	if !strings.Contains(screen, "ran run two") || strings.Contains(screen, "run one") {
		t.Errorf("screen of the failure = %q", screen)
	}
	calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
	if string(calls) != "run one\nrun two\n" {
		t.Errorf("calls = %q", calls)
	}
}

func TestConfigIsLoadedByTmux(t *testing.T) {
	tmuxBin := requireTmux(t)
	dir := t.TempDir()
	self := filepath.Join(dir, "ai box")
	if err := os.WriteFile(self, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s := New(Options{
		Tmux: tmuxBin, Docker: fakeDocker(t, dir), Self: self, BoxID: "tc" + filepath.Base(dir),
		Dir: filepath.Join(dir, "tmux"), Cwd: dir, Env: testEnv(t),
	})
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := s.Run(ctx, docker.RunSpec{Args: []string{"run"}}); err != nil {
		t.Fatal(err)
	}
	show := func(args ...string) string {
		out, err := s.tmux(ctx, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %v: %v: %s", args, err, out)
		}
		return string(out)
	}
	if got := show("show-options", "-gv", "status-left"); !strings.Contains(got, "'"+self+"' internal status tc") {
		t.Errorf("status-left = %q", got)
	}
	if got := show("show-options", "-gv", "status-right"); !strings.Contains(got, "F1 Menu") {
		t.Errorf("status-right = %q", got)
	}
	if got := show("list-keys", "-T", "root", "F1"); !strings.Contains(got, "display-popup") || !strings.Contains(got, "internal menu tc") {
		t.Errorf("F1 binding = %q", got)
	}
	if out, err := s.tmux(ctx, "list-keys", "-T", "prefix").CombinedOutput(); err == nil && strings.TrimSpace(string(out)) != "" {
		t.Errorf("prefix table is not empty: %q", out)
	}
}

func TestConfigKeepsMouseBindings(t *testing.T) {
	bin := requireTmux(t)
	dir := t.TempDir()
	conf, err := Config(ConfigOptions{BoxID: "x", Self: "/bin/true"})
	if err != nil {
		t.Fatal(err)
	}
	confFile := filepath.Join(dir, "tmux.conf")
	if err := os.WriteFile(confFile, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	server := "ai-box-tm" + filepath.Base(dir)
	sockEnv := testEnv(t)
	run := func(args ...string) string {
		cmd := exec.Command(bin, append([]string{"-L", server}, args...)...)
		cmd.Env = sockEnv
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	run("-f", confFile, "new-session", "-d", "-s", SessionName, "sleep 30")
	defer run("kill-server")
	root := run("list-keys", "-T", "root")
	for _, want := range []string{"WheelUpPane", "MouseDrag1Pane", "F1", "User0"} {
		if !strings.Contains(root, want) {
			t.Errorf("root table lacks %s:\n%s", want, root)
		}
	}
	if !strings.Contains(run("list-keys", "-T", "copy-mode"), "WheelUpPane") {
		t.Error("copy-mode table lacks WheelUpPane")
	}
	if got := run("list-keys", "-T", "prefix"); strings.Contains(got, "bind-key") {
		t.Errorf("prefix table isn't empty:\n%s", got)
	}
}

// testEnv is the environment of a tmux client with its own socket folder.
func testEnv(t *testing.T) []string {
	t.Helper()
	return append(os.Environ(), "TMUX_TMPDIR="+shortTempDir(t))
}

// shortTempDir makes a folder for tmux sockets, whose paths are limited in
// length.
func shortTempDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "x")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func TestCloseRemovesTheSocket(t *testing.T) {
	tmuxBin := requireTmux(t)
	dir := t.TempDir()
	env := testEnv(t)
	id := "tk" + filepath.Base(dir)
	s := New(Options{
		Tmux: tmuxBin, Docker: fakeDocker(t, dir), Self: "/bin/true", BoxID: id,
		Dir: filepath.Join(dir, "tmux"), Cwd: dir, Env: env,
	})
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := s.Run(ctx, docker.RunSpec{Args: []string{"run"}}); err != nil {
		t.Fatal(err)
	}
	sock := SocketPath(env, id)
	if _, err := os.Stat(sock); err != nil {
		t.Fatalf("socket missing while running: %v", err)
	}
	s.Close()
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Errorf("socket still there after Close: %v", err)
	}
}

func TestSweepStaleSockets(t *testing.T) {
	dir := shortTempDir(t)
	listen := func(name string) *net.UnixListener {
		l, err := net.Listen("unix", filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		ul := l.(*net.UnixListener)
		ul.SetUnlinkOnClose(false)
		return ul
	}
	listen("ai-box-stale").Close()
	listen("other-stale").Close()
	live := listen("ai-box-live")
	defer live.Close()
	os.WriteFile(filepath.Join(dir, "ai-box-file"), nil, 0o600)
	if n := SweepStaleSockets(dir); n != 1 {
		t.Errorf("removed %d sockets", n)
	}
	for name, want := range map[string]bool{"ai-box-stale": false, "other-stale": true, "ai-box-live": true, "ai-box-file": true} {
		_, err := os.Stat(filepath.Join(dir, name))
		if (err == nil) != want {
			t.Errorf("%s exists = %v, want %v", name, err == nil, want)
		}
	}
}

func TestSessionRefusesDefaultTmuxFoldersAndServers(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	mk := func(boxID string, env []string) *Session {
		return New(Options{Tmux: "tmux", Docker: fakeDocker(t, dir), BoxID: boxID, Dir: dir, Env: env})
	}
	good := mk("tx", []string{"TMUX_TMPDIR=" + shortTempDir(t)})
	if err := good.tmux(ctx, "list-sessions").Err; err != nil {
		t.Errorf("socket folder in the temp folder: %v", err)
	}
	for name, s := range map[string]*Session{
		"default socket folder": mk("tx", nil),
		"socket folder outside": mk("tx", []string{"TMUX_TMPDIR=/var/run"}),
		"default server":        mk("", []string{"TMUX_TMPDIR=" + shortTempDir(t)}),
	} {
		if err := s.tmux(ctx, "list-sessions").Err; err == nil || !strings.Contains(err.Error(), "test guard") {
			t.Errorf("%s: error = %v, want a refusal", name, err)
		}
	}
	if _, err := mk("tx", nil).Run(ctx, docker.RunSpec{Args: []string{"run"}}); err == nil {
		t.Error("Run started a session in the default socket folder")
	}
}

func TestCheckSocketDir(t *testing.T) {
	if err := CheckSocketDir([]string{"TMUX_TMPDIR=" + shortTempDir(t)}); err != nil {
		t.Error(err)
	}
	for _, env := range [][]string{nil, {"TMUX_TMPDIR=/tmp"}, {"TMUX_TMPDIR="}} {
		if err := CheckSocketDir(env); err == nil {
			t.Errorf("accepted %v", env)
		}
	}
}
