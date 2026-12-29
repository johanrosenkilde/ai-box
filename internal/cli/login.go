package cli

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/spf13/cobra"

	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/cred"
	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/image"
	"github.com/johanrosenkilde/ai-box/internal/login"
	"github.com/johanrosenkilde/ai-box/internal/paths"
	"github.com/johanrosenkilde/ai-box/internal/termutil"
	"github.com/johanrosenkilde/ai-box/internal/testguard"
)

// credentialStore is where ai-box keeps the credentials that it obtained: the
// macOS Keychain, or files in the data folder on other systems and while the
// test guard is active.
func credentialStore(p paths.Paths) cred.Store {
	if runtime.GOOS == "darwin" && !testguard.Active() {
		return cred.Keychain{}
	}
	return cred.FileStore{Dir: filepath.Join(p.Data, "credentials")}
}

func newLoginCmd() *cobra.Command {
	var name string
	var status bool
	cmd := &cobra.Command{
		Use:   "login HARNESS [KIND]",
		Short: "Log in to a model provider and store the credential",
		Long: "Runs the harness's own login in a throwaway container, then asks you to paste the\n" +
			"resulting token into a hidden prompt, and stores it (in the macOS Keychain on a Mac).\n" +
			"Boxes get a placeholder; the real token stays on the host.",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, a, kind, err := loginTarget(args)
			if err != nil {
				return err
			}
			l, err := newLogin(cmd, p)
			if err != nil {
				return err
			}
			if status {
				ok, err := l.Status(a, kind, name)
				if err != nil {
					return err
				}
				if !ok {
					return &ExitError{Code: 1}
				}
				return nil
			}
			return l.Login(cmd.Context(), a, kind, name)
		},
	}
	cmd.Flags().StringVar(&name, "name", "", `name of the login (default "default")`)
	cmd.Flags().BoolVar(&status, "status", false, "show whether a token is stored, without logging in")
	return cmd
}

func newLogoutCmd() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "logout HARNESS [KIND]",
		Short: "Remove a stored credential",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, a, kind, err := loginTarget(args)
			if err != nil {
				return err
			}
			l, err := newLogin(cmd, p)
			if err != nil {
				return err
			}
			return l.Logout(a, kind, name)
		},
	}
	cmd.Flags().StringVar(&name, "name", "", `name of the login (default "default")`)
	return cmd
}

func loginTarget(args []string) (paths.Paths, harness.Adapter, string, error) {
	p, err := paths.FromEnv()
	if err != nil {
		return p, nil, "", err
	}
	a, err := harness.Get(args[0])
	if err != nil {
		return p, nil, "", &UsageError{Msg: err.Error()}
	}
	kind := ""
	if len(args) == 2 {
		kind = args[1]
	}
	return p, a, kind, nil
}

func newLogin(cmd *cobra.Command, p paths.Paths) (*login.Login, error) {
	cfg, err := config.Load(p.Config)
	if err != nil {
		return nil, err
	}
	runner := docker.NewExec()
	stderr := cmd.ErrOrStderr()
	tty := termutil.IsTerminal(cmd.InOrStdin()) && termutil.IsTerminal(cmd.OutOrStdout())
	l := &login.Login{
		Docker: runner, Images: &image.Builder{Runner: runner, Paths: p, Out: stderr}, Config: cfg,
		Store: credentialStore(p),
		Stdin: cmd.InOrStdin(), Stdout: cmd.OutOrStdout(), Stderr: stderr,
		TTY: tty, UID: os.Getuid(), GID: os.Getgid(),
	}
	if in, ok := cmd.InOrStdin().(*os.File); ok && tty {
		l.Prompter = login.TerminalPrompter{In: in, Out: stderr}
	}
	return l, nil
}
