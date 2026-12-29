package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/image"
	"github.com/johanrosenkilde/ai-box/internal/launch"
	"github.com/johanrosenkilde/ai-box/internal/paths"
	"github.com/johanrosenkilde/ai-box/internal/status"
	"github.com/johanrosenkilde/ai-box/internal/testguard"
	"github.com/johanrosenkilde/ai-box/internal/tmux"
	"github.com/johanrosenkilde/ai-box/internal/transcribe"
	"github.com/johanrosenkilde/ai-box/internal/ui/menu"
)

// newInternalCmd groups the commands that ai-box runs on itself. They are
// hidden from the help.
func newInternalCmd() *cobra.Command {
	c := &cobra.Command{
		Use:    "internal",
		Short:  "Commands that ai-box runs on itself",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE:   func(cmd *cobra.Command, args []string) error { return cmd.Help() },
	}
	c.AddCommand(&cobra.Command{
		Use:   "harnesses",
		Short: "List the harness adapters registered in this binary",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, n := range harness.Names() {
				fmt.Fprintln(cmd.OutOrStdout(), n)
			}
			return nil
		},
	})
	c.AddCommand(newInternalStatusCmd(), newInternalMenuCmd(), newInternalUpdateCmd())
	return c
}

// newInternalStatusCmd prints the line of the tmux status bar.
func newInternalStatusCmd() *cobra.Command {
	var titleOnly bool
	cmd := &cobra.Command{
		Use:   "status [--title] BOX",
		Short: "Print the status bar line of a running box",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := openStore(cmd)
			if err != nil {
				return err
			}
			pp, err := paths.FromEnv()
			if err != nil {
				return err
			}
			b, err := launch.LoadBox(store, pp, args[0])
			if err != nil {
				return err
			}
			if titleOnly {
				fmt.Fprintln(cmd.OutOrStdout(), tmux.EscapeText(tmux.Title(b)))
				return nil
			}
			st, ok, _ := status.Read(store.StatusDir(b.ID))
			state := status.Effective(st, ok, store.IsRunning(b.ID), time.Now())
			fmt.Fprintln(cmd.OutOrStdout(), tmux.StatusLine(b, state))
			return nil
		},
	}
	cmd.Flags().BoolVar(&titleOnly, "title", false, "print only the title, for the terminal window")
	return cmd
}

// newInternalMenuCmd runs the F1 menu in the tmux popup.
func newInternalMenuCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "menu BOX",
		Short: "Run the F1 menu of a running box",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in, ok := cmd.InOrStdin().(*os.File)
			if !ok {
				return fmt.Errorf("the menu needs a terminal")
			}
			env, b, err := menuEnv(cmd, args[0])
			if err != nil {
				return err
			}
			m := menu.New(b, env)
			if err := menu.Run(in, cmd.OutOrStdout(), m); err != nil {
				return err
			}
			if m.Applied {
				fmt.Fprintln(cmd.ErrOrStderr(), "restarting")
			}
			return nil
		},
	}
}

// menuEnv connects the F1 menu to the store, the config and docker.
func menuEnv(cmd *cobra.Command, ref string) (menu.Env, *box.Box, error) {
	p, err := paths.FromEnv()
	if err != nil {
		return menu.Env{}, nil, err
	}
	store := box.NewStore(p.BoxesDir())
	b, err := launch.LoadBox(store, p, ref)
	if err != nil {
		return menu.Env{}, nil, err
	}
	if !store.IsRunning(b.ID) {
		return menu.Env{}, nil, fmt.Errorf("box %s is not running", launch.ShortID(b.ID))
	}
	// A stealth box keeps its full box in the cache folder, and the data
	// folder only has the minimal entry.
	full := store
	if b.Stealth {
		full = launch.StealthStore(p)
	}
	cfg, err := config.Load(p.Config)
	if err != nil {
		return menu.Env{}, nil, err
	}
	home, err := testguard.UserHomeDir()
	if err != nil {
		return menu.Env{}, nil, err
	}
	id := b.ID
	return menu.Env{
		Home:     home,
		Profiles: sameHarnessProfiles(cfg, b),
		SetTitle: func(title string) error {
			_, err := full.Update(id, func(b *box.Box) {
				b.Title = title
				b.TitleSource = box.TitleFromUser
				if title == "" {
					b.TitleSource = box.TitleFromHarness
				}
			})
			return err
		},
		Transcript: func() (string, error) {
			if b.Stealth {
				// The box in memory is a snapshot; the title can have changed.
				cur, err := full.Load(id)
				if err != nil {
					return "", err
				}
				dir, err := launch.StealthTranscriptDir(cur)
				if err != nil {
					return "", err
				}
				return launch.StealthTranscript(cmd.Context(), docker.NewExec(), p,
					harness.HostInfo{UID: os.Getuid(), GID: os.Getgid()}, cur, dir)
			}
			a, err := harness.Get(b.Harness)
			if err != nil {
				return "", err
			}
			s, ok, err := a.Session(store.StateDir(id))
			if err != nil {
				return "", err
			}
			if !ok {
				return "", fmt.Errorf("no conversation yet")
			}
			md, err := transcribe.Markdown(a, b, s)
			if err != nil {
				return "", err
			}
			name := transcribe.FileName(b, launch.ShortID(id))
			if err := os.WriteFile(name, []byte(md), 0o644); err != nil {
				return "", err
			}
			abs, _ := filepath.Abs(name)
			return abs, nil
		},
		TranscriptDest: func() string {
			if !b.Stealth {
				return ""
			}
			dest, err := launch.StealthTranscriptPath(b)
			if err != nil {
				return ""
			}
			return dest
		},
		Apply: func(c menu.Change) error {
			if _, err := full.Update(id, func(b *box.Box) {
				b.Mounts = c.Mounts
				if c.Profile != "" {
					b.Profile = c.Profile
				}
			}); err != nil {
				return err
			}
			return launch.RequestRestart(cmd.Context(), docker.NewExec(), p, id)
		},
	}, b, nil
}

// sameHarnessProfiles lists the valid profiles that use the box's harness.
func sameHarnessProfiles(cfg *config.Config, b *box.Box) []string {
	var out []string
	for _, name := range cfg.ProfileNames() {
		if r, err := cfg.Resolve(name); err == nil && r.Harness == b.Harness {
			out = append(out, name)
		}
	}
	return out
}

// newInternalUpdateCmd is the background harness update that a launch starts
// when the last check is older than the update interval.
func newInternalUpdateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "update HARNESS",
		Short: "Check for a new harness version and build it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := paths.FromEnv()
			if err != nil {
				return err
			}
			cfg, err := config.Load(p.Config)
			if err != nil {
				return err
			}
			adapter, err := harness.Get(args[0])
			if err != nil {
				return err
			}
			release, ok, err := image.TryLock(p.UpdateLock())
			if err != nil {
				return err
			}
			if !ok {
				fmt.Fprintf(cmd.ErrOrStderr(), "%s: an update is already running\n", time.Now().Format(time.RFC3339))
				return nil
			}
			defer release()
			stderr := cmd.ErrOrStderr()
			fmt.Fprintf(stderr, "%s: checking for a new %s version\n", time.Now().Format(time.RFC3339), adapter.Name())
			up := &image.Updater{Builder: &image.Builder{Runner: docker.NewExec(), Paths: p, Out: stderr}}
			var profiles []*config.Resolved
			for _, n := range cfg.ProfileNames() {
				if r, err := cfg.Resolve(n); err == nil {
					profiles = append(profiles, r)
				}
			}
			out, err := up.Update(cmd.Context(), adapter, cfg.BaseDockerfile, profiles)
			if err != nil {
				fmt.Fprintf(stderr, "%s: update failed: %v\n", time.Now().Format(time.RFC3339), err)
				return err
			}
			fmt.Fprintf(stderr, "%s: %s is at %s\n", time.Now().Format(time.RFC3339), adapter.Name(), out.Version)
			return nil
		},
	}
}
