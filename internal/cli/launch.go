package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/github"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/image"
	"github.com/johanrosenkilde/ai-box/internal/launch"
	"github.com/johanrosenkilde/ai-box/internal/paths"
	"github.com/johanrosenkilde/ai-box/internal/termutil"
	"github.com/johanrosenkilde/ai-box/internal/testguard"
	"github.com/johanrosenkilde/ai-box/internal/tmux"
)

// newOptions holds the flags of `ai-box new`.
type newOptions struct {
	profile string
	mounts  []string
	blank   bool
	stealth bool
	title   string
	plain   bool
	update  bool
}

func (o *newOptions) addFlags(cmd *cobra.Command) {
	f := cmd.Flags()
	f.StringVarP(&o.profile, "profile", "p", "", "profile to use")
	f.StringArrayVarP(&o.mounts, "mount", "m", nil, "mount a folder: PATH or PATH:rw (repeatable)")
	f.BoolVar(&o.blank, "blank", false, "use an empty working folder instead of the current folder")
	f.BoolVar(&o.stealth, "stealth", false, "leave no trace on the host")
	f.StringVar(&o.title, "title", "", "set the box title")
	f.BoolVar(&o.plain, "plain", false, "run without tmux")
	f.BoolVar(&o.update, "update", false, "check for a new harness version and build it first")
}

// harnessArgs returns the arguments after `--`, and an error for unknown
// words before it.
func harnessArgs(cmd *cobra.Command, args []string) ([]string, error) {
	dash := cmd.ArgsLenAtDash()
	if dash < 0 {
		dash = len(args)
	}
	if dash > 0 {
		return nil, &UsageError{Msg: fmt.Sprintf("unknown command or argument %q", args[0])}
	}
	return args[dash:], nil
}

func allowDash(cmd *cobra.Command, args []string) error {
	_, err := harnessArgs(cmd, args)
	return err
}

func newNewCmd() *cobra.Command {
	var o newOptions
	cmd := &cobra.Command{
		Use:   "new [flags] [-- HARNESS ARGS...]",
		Short: "Start a new box",
		Args:  allowDash,
		RunE:  func(cmd *cobra.Command, args []string) error { return runNew(cmd, args, &o) },
	}
	o.addFlags(cmd)
	return cmd
}

func runNew(cmd *cobra.Command, args []string, o *newOptions) error {
	hargs, err := harnessArgs(cmd, args)
	if err != nil {
		return err
	}
	l, err := newLauncher(cmd, o.plain)
	if err != nil {
		return err
	}
	code, err := l.New(cmd.Context(), launch.NewRequest{
		Profile: o.profile, Mounts: o.mounts, Blank: o.blank, Stealth: o.stealth,
		Title: o.title, HarnessArgs: hargs, Update: o.update,
	})
	return exitWith(code, err)
}

func newResumeCmd() *cobra.Command {
	var profile string
	var plain, last, all bool
	cmd := &cobra.Command{
		Use:   "resume [flags] [BOX]",
		Short: "Resume a box",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := openStore(cmd)
			if err != nil {
				return err
			}
			ref := ""
			if len(args) == 1 {
				ref = args[0]
			}
			if last {
				if ref != "" {
					return &UsageError{Msg: "--last takes no box"}
				}
				b, err := lastBox(cmd, store)
				if err != nil {
					return err
				}
				ref = b.ID
			} else {
				if all && ref != "" {
					return &UsageError{Msg: "--all takes no box"}
				}
				if all && !interactive(cmd) {
					return &UsageError{Msg: "--all needs a terminal"}
				}
				var b *box.Box
				var err error
				switch {
				case all:
					b, err = pickAny(cmd, store)
				case ref == "":
					b, err = resolveRepoBox(cmd, store)
				default:
					b, err = resolveBox(cmd, store, ref)
				}
				if err != nil {
					return err
				}
				ref = b.ID
			}
			return resumeBox(cmd, ref, profile, plain)
		},
	}
	cmd.Flags().StringVarP(&profile, "profile", "p", "", "profile to use")
	cmd.Flags().BoolVar(&plain, "plain", false, "run without tmux")
	cmd.Flags().BoolVar(&all, "all", false, "open the picker on all boxes, not only this repo's")
	cmd.Flags().BoolVar(&last, "last", false, "resume the most recent stopped box of this repo")
	return cmd
}

// lastBox is the most recently active stopped box of the current folder's
// repo.
func lastBox(cmd *cobra.Command, store *box.Store) (*box.Box, error) {
	cur, err := currentRepo(cmd.Context())
	if err != nil {
		return nil, err
	}
	rows, err := loadRows(cmd, store)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if !r.Stealth && !r.Running && r.Repo != nil && r.Repo.ID == cur.ID {
			return r.Box, nil
		}
	}
	return nil, fmt.Errorf("no stopped box for the repo %s", cur.ID)
}

func resumeBox(cmd *cobra.Command, ref, profile string, plain bool) error {
	l, err := newLauncher(cmd, plain)
	if err != nil {
		return err
	}
	code, err := l.Resume(cmd.Context(), launch.ResumeRequest{Box: ref, Profile: profile})
	return exitWith(code, err)
}

func exitWith(code int, err error) error {
	if err != nil {
		return err
	}
	if code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}

// newLauncher wires the launcher to the real host. With a terminal on stdin
// and stdout, and tmux 3.2 or later installed, the box runs in tmux unless
// plain is set.
func newLauncher(cmd *cobra.Command, plain bool) (*launch.Launcher, error) {
	p, err := paths.FromEnv()
	if err != nil {
		return nil, err
	}
	cfg, err := config.Load(p.Config)
	if err != nil {
		return nil, err
	}
	stderr := cmd.ErrOrStderr()
	for _, w := range cfg.Warnings {
		fmt.Fprintf(stderr, "warn: %s\n", w)
	}
	home, err := testguard.UserHomeDir()
	if err != nil {
		return nil, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	runner := docker.NewExec()
	hostEnv := map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			hostEnv[k] = v
		}
	}
	tty := termutil.IsTerminal(cmd.InOrStdin()) && termutil.IsTerminal(cmd.OutOrStdout())
	var prompter launch.MountPrompter
	if in, ok := cmd.InOrStdin().(*os.File); ok && tty {
		prompter = &launch.TerminalPrompter{In: in, Out: stderr, Home: home}
	}
	l := &launch.Launcher{
		Prompter: prompter,
		Paths:    p,
		Store:    box.NewStore(p.BoxesDir()),
		Docker:   runner,
		Config:   cfg,
		Images:   &image.Builder{Runner: runner, Paths: p, Out: stderr},
		Host: harness.HostInfo{
			Home: home, UID: os.Getuid(), GID: os.Getgid(), Platform: runtime.GOOS + "/" + runtime.GOARCH,
		},
		Creds:       credentialStore(p),
		GitHub:      github.GH{},
		StartUpdate: startUpdate(p),
		HostEnv:     hostEnv,
		Cwd:         cwd,
		Stdin:       cmd.InOrStdin(),
		Stdout:      cmd.OutOrStdout(),
		Stderr:      stderr,
		TTY:         tty,
	}
	if tty && !plain {
		useTmux(cmd, l, runner)
	}
	return l, nil
}

// useTmux makes the launcher run boxes in tmux, or warns and keeps the plain
// frontend when tmux can't be used.
func useTmux(cmd *cobra.Command, l *launch.Launcher, runner *docker.Exec) {
	stderr := cmd.ErrOrStderr()
	bin, err := exec.LookPath("tmux")
	if err == nil {
		err = tmux.Available(cmd.Context(), bin)
	}
	if err != nil {
		fmt.Fprintf(stderr, "warn: running without tmux (%v); the F1 menu is not available\n", err)
		return
	}
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "warn: running without tmux: %v\n", err)
		return
	}
	tmux.SweepStaleSockets(tmux.SocketDir(os.Environ()))
	in, _ := cmd.InOrStdin().(*os.File)
	l.TTY = true
	l.NewFrontend = func(id string) launch.Frontend {
		return tmux.New(tmux.Options{
			Tmux: bin, Docker: runner.Path(), Self: self, BoxID: id,
			Dir: filepath.Join(l.Paths.RunDir(id), "tmux"), Cwd: l.Cwd, Env: os.Environ(),
			Attach: true, Stdin: in, Stdout: cmd.OutOrStdout(), Stderr: stderr,
		})
	}
}

// startUpdate returns the function that starts `ai-box internal update` as a
// detached process, with its output appended to the update log.
func startUpdate(p paths.Paths) func(string) error {
	return func(harnessName string) error {
		self, err := os.Executable()
		if err != nil {
			return err
		}
		if err := os.MkdirAll(p.Cache, 0o755); err != nil {
			return err
		}
		log, err := os.OpenFile(p.UpdateLog(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer log.Close()
		cmd := exec.Command(self, "internal", "update", harnessName)
		cmd.Stdout, cmd.Stderr = log, log
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			return err
		}
		return cmd.Process.Release()
	}
}
