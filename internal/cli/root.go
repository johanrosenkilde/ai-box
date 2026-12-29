// Package cli defines the ai-box command line.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
)

// UsageError marks an error caused by wrong command line usage.
type UsageError struct{ Msg string }

func (e *UsageError) Error() string { return e.Msg }

// ExitCodeOwnError is the exit code for ai-box's own errors.
const ExitCodeOwnError = 2

// NewRoot builds the root command writing to the given streams.
func NewRoot(stdin io.Reader, stdout, stderr io.Writer) *cobra.Command {
	var o newOptions
	root := &cobra.Command{
		Use:           "ai-box [flags] [-- HARNESS ARGS...]",
		Short:         "Run a coding agent in a Docker container",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          allowDash,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runNew(cmd, args, &o)
		},
	}
	o.addFlags(root)
	root.SetIn(stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.AddCommand(newNewCmd(), newResumeCmd(), newLsCmd(), newShowCmd(), newSearchCmd(), newTranscribeCmd(), newRmCmd(), newMoveCmd(), newProfilesCmd(), newLoginCmd(), newLogoutCmd(), newInternalCmd())
	return root
}

// Execute runs the CLI and returns the process exit code.
func Execute(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	root := NewRoot(stdin, stdout, stderr)
	root.SetArgs(args)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := root.ExecuteContext(ctx); err != nil {
		var ee *ExitError
		if errors.As(err, &ee) {
			return ee.Code
		}
		fmt.Fprintf(stderr, "error: %v\n", err)
		return ExitCodeOwnError
	}
	return 0
}

// ExitError asks Execute to exit with a specific code, for example the
// harness's own exit code.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("exit code %d", e.Code) }
