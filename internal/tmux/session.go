package tmux

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/testguard"
)

// doneChannel is the tmux wait-for channel that the pane's script signals
// when the container has exited.
const doneChannel = "ai-box-pane-done"

// Options configure a Session.
type Options struct {
	// Tmux is the tmux executable, and Docker the docker executable that the
	// pane runs. Self is the ai-box executable that the status bar and the
	// F1 popup run.
	Tmux, Docker, Self string
	BoxID              string
	// Dir holds the files of the session: the config, the environment of
	// the container and the exit code. It is private to the user.
	Dir string
	// Cwd is the folder where the pane starts, so that the F1 menu writes
	// transcripts there.
	Cwd string
	// Env is the environment of the tmux client and so of the server. The
	// TMUX variable is dropped, so that a session inside another tmux works.
	Env []string
	// Attach connects the user's terminal to the session. When false the
	// session runs detached, which tests use.
	Attach                bool
	Stdin                 io.Reader
	Stdout, Stderr        io.Writer
	Width, Height         int
	StartTimeout          time.Duration
	StatusIntervalSeconds int
}

// Session is a private tmux server with one pane that runs the container.
// The pane survives the container, so a restart reuses the same terminal.
type Session struct {
	o        Options
	started  bool
	attached chan struct{} // closed when the attached client has exited
}

// New returns a session that isn't started yet.
func New(o Options) *Session { return &Session{o: o} }

func (s *Session) path(name string) string { return filepath.Join(s.o.Dir, name) }

func (s *Session) env() []string {
	var out []string
	for _, kv := range s.o.Env {
		if !strings.HasPrefix(kv, "TMUX=") && !strings.HasPrefix(kv, "TMUX_PANE=") {
			out = append(out, kv)
		}
	}
	return out
}

// tmux builds a tmux command on the box's private server. While the test guard is active, the command fails to start unless it
// uses a named server in a socket folder inside the temp folder.
func (s *Session) tmux(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, s.o.Tmux, append([]string{"-L", ServerName(s.o.BoxID)}, args...)...)
	cmd.Env = s.env()
	cmd.Err = s.guard()
	return cmd
}

// guard is the test guard's check of a tmux call.
func (s *Session) guard() error {
	if !testguard.Active() {
		return nil
	}
	if s.o.BoxID == "" {
		return errors.New("refusing to use the default tmux server: the test guard is active")
	}
	return CheckSocketDir(s.env())
}

// PaneArgv returns the command that the pane runs: a small script that sources
// the environment file, runs docker, records the exit code, saves the screen
// after a failure and signals the launcher.
func (s *Session) PaneArgv(dockerArgs []string) []string {
	const script = `code=$1; screen=$2; tmuxbin=$3; envfile=$4; ch=$5; shift 5
. "$envfile"
"$@"; rc=$?
printf '%s\n' "$rc" > "$code"
if [ "$rc" -ne 0 ]; then "$tmuxbin" capture-pane -p -t "$TMUX_PANE" > "$screen"; fi
"$tmuxbin" wait-for -S "$ch"
exit "$rc"`
	argv := []string{"sh", "-c", script, "sh",
		s.path("code"), s.path("screen"), s.o.Tmux, s.path("env"), doneChannel, s.o.Docker}
	return append(argv, dockerArgs...)
}

// EnvFile renders KEY=VALUE pairs as a shell file that exports them.
func EnvFile(env []string) string {
	sorted := append([]string(nil), env...)
	sort.Strings(sorted)
	var b strings.Builder
	for _, kv := range sorted {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		fmt.Fprintf(&b, "export %s=%s\n", k, shellQuote(v))
	}
	return b.String()
}

// Run runs the container in the pane and returns its exit code. The first
// call starts the tmux server, later calls restart the pane.
func (s *Session) Run(ctx context.Context, spec docker.RunSpec) (int, error) {
	if err := testguard.CheckDocker(s.o.Docker); err != nil {
		return -1, err
	}
	if err := os.MkdirAll(s.o.Dir, 0o700); err != nil {
		return -1, err
	}
	for _, f := range []string{"code", "screen"} {
		os.Remove(s.path(f))
	}
	if err := os.WriteFile(s.path("env"), []byte(EnvFile(spec.Env)), 0o600); err != nil {
		return -1, err
	}
	argv := s.PaneArgv(spec.Args)
	if !s.started {
		if err := s.start(ctx, argv); err != nil {
			return -1, err
		}
		s.started = true
	} else {
		args := append([]string{"respawn-pane", "-k", "-t", PaneTarget}, argv...)
		if out, err := s.tmux(ctx, args...).CombinedOutput(); err != nil {
			return -1, fmt.Errorf("restarting the tmux pane: %v: %s", err, bytes.TrimSpace(out))
		}
	}
	return s.wait(ctx)
}

func (s *Session) start(ctx context.Context, argv []string) error {
	conf, err := Config(ConfigOptions{BoxID: s.o.BoxID, Self: s.o.Self, StatusInterval: s.o.StatusIntervalSeconds})
	if err != nil {
		return err
	}
	confFile := s.path("tmux.conf")
	if err := os.WriteFile(confFile, []byte(conf), 0o600); err != nil {
		return err
	}
	args := []string{"-f", confFile, "new-session", "-s", SessionName}
	if s.o.Cwd != "" {
		args = append(args, "-c", s.o.Cwd)
	}
	if !s.o.Attach {
		w, h := s.o.Width, s.o.Height
		if w == 0 {
			w, h = 200, 50
		}
		args = append(args, "-d", "-x", fmt.Sprint(w), "-y", fmt.Sprint(h))
	}
	args = append(args, argv...)
	cmd := s.tmux(context.WithoutCancel(ctx), args...)
	if !s.o.Attach {
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("starting tmux: %v: %s", err, bytes.TrimSpace(out))
		}
		return nil
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = s.o.Stdin, s.o.Stdout, s.o.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting tmux: %w", err)
	}
	s.attached = make(chan struct{})
	go func() {
		cmd.Wait()
		close(s.attached)
	}()
	timeout := s.o.StartTimeout
	if timeout == 0 {
		timeout = 10 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		if s.tmux(ctx, "has-session", "-t", SessionName).Run() == nil {
			return nil
		}
		select {
		case <-s.attached:
			return errors.New("tmux exited before the session was ready")
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			return errors.New("tmux did not start a session in time")
		}
	}
}

// wait blocks until the pane's script has signalled that the container is
// gone, and returns the exit code.
func (s *Session) wait(ctx context.Context) (int, error) {
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.tmux(wctx, "wait-for", doneChannel).Run() }()
	var attached <-chan struct{} = s.attached
	select {
	case err := <-done:
		if err != nil {
			return -1, fmt.Errorf("waiting for the container: %w", err)
		}
	case <-attached:
		return -1, errors.New("the tmux session ended")
	case <-ctx.Done():
		return -1, ctx.Err()
	}
	data, err := os.ReadFile(s.path("code"))
	if err != nil {
		return -1, fmt.Errorf("reading the exit code: %w", err)
	}
	var code int
	if _, err := fmt.Sscan(strings.TrimSpace(string(data)), &code); err != nil {
		return -1, fmt.Errorf("reading the exit code: %w", err)
	}
	return code, nil
}

// Close ends the tmux server and returns the last screen of a failed
// container, when there is one.
func (s *Session) Close() string {
	if s.started {
		s.tmux(context.Background(), "kill-server").Run()
		defer os.Remove(SocketPath(s.env(), s.o.BoxID))
		if s.attached != nil {
			select {
			case <-s.attached:
			case <-time.After(5 * time.Second):
			}
		}
		s.started = false
	}
	data, err := os.ReadFile(s.path("screen"))
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(data), " \n\t") + "\n"
}

// Capture returns the visible text of the pane, for tests.
func (s *Session) Capture(ctx context.Context) (string, error) {
	out, err := s.tmux(ctx, "capture-pane", "-p", "-t", PaneTarget).Output()
	return string(out), err
}

// Available reports whether the tmux executable can be used, and why not
// when it can't.
func Available(ctx context.Context, tmuxBin string) error {
	out, err := exec.CommandContext(ctx, tmuxBin, "-V").Output()
	if err != nil {
		return err
	}
	major, minor, err := ParseVersion(string(out))
	if err != nil {
		return err
	}
	if !VersionOK(major, minor) {
		return ErrTooOld
	}
	return nil
}
